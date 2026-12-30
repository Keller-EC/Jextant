package joomla

import (
	"context"
	"errors"
	"strings"

	"github.com/Keller-EC/Jextant/internal/fetch"
	"github.com/Keller-EC/Jextant/internal/manifest"
	"github.com/Keller-EC/Jextant/internal/model"
	"github.com/Keller-EC/Jextant/internal/version"
)

const (
	statusOK                  = 200
	statusMultipleChoices     = 300
	statusUnauthorized        = 401
	statusForbidden           = 403
	statusNotFound            = 404
	statusNotAcceptable       = 406
	statusProxyAuthRequired   = 407
	statusGone                = 410
	statusTooManyRequests     = 429
	statusInternalServerError = 500
	statusServiceUnavailable  = 503
)

// Paths of the public Joomla core files used for detection and versioning.
const (
	PathJoomlaManifest = "administrator/manifests/files/joomla.xml"
	PathLanguageMeta   = "language/en-GB/langmetadata.xml"
	PathLanguageLegacy = "language/en-GB/en-GB.xml"
)

// Getter fetches a path below the scan target.
type Getter interface {
	Get(ctx context.Context, path string) (*fetch.Response, error)
}

// Core is the result of checking Joomla core files.
type Core struct {
	Signals Signals
	Version model.Version
}

type sourceResult struct {
	path       string
	kind       string
	signal     bool
	versionRaw string
	versionOK  bool
	ver        version.Version
	reason     string
	httpStatus int
}

// CheckCore reads the core manifest and language files and derives the core version.
func CheckCore(ctx context.Context, g Getter) (Core, error) {
	core := Core{Version: unknownVersion(model.ReasonNoSource)}
	var all []sourceResult

	manifestResult, err := readManifestSource(ctx, g)
	if err != nil {
		return core, err
	}
	all = append(all, manifestResult)
	if manifestResult.signal {
		core.Signals.joomlaXML = true
	}

	var languageResult sourceResult
	for _, path := range []string{PathLanguageMeta, PathLanguageLegacy} {
		res, err := readLanguageSource(ctx, g, path)
		if err != nil {
			if res.signal {
				core.Signals.languageFile = true
			}
			core.Version = buildCoreVersion(manifestResult, languageResult, all)
			return core, err
		}
		all = append(all, res)
		if res.signal {
			core.Signals.languageFile = true
		}
		if res.versionOK {
			languageResult = res
			break
		}
	}

	core.Version = buildCoreVersion(manifestResult, languageResult, all)
	return core, nil
}

// HasCoreManifest reports whether the current base serves the core manifest.
func HasCoreManifest(ctx context.Context, g Getter) (bool, error) {
	res, err := readManifestSource(ctx, g)
	return res.signal, err
}

func readManifestSource(ctx context.Context, g Getter) (sourceResult, error) {
	s := sourceResult{path: PathJoomlaManifest, kind: "manifest"}
	resp, err := g.Get(ctx, PathJoomlaManifest)
	if err != nil {
		if fatalFetchError(ctx, err) {
			return s, err
		}
		s.reason = model.ReasonRequestFailed
		return s, nil
	}
	if resp.Status != statusOK {
		s.reason = statusReason(resp.Status)
		return s, nil
	}
	if resp.Truncated {
		s.reason = model.ReasonInvalid
		return s, nil
	}

	parsed, err := manifest.Parse(resp.Body)
	if err != nil || parsed.Type != "file" || parsed.Name != "files_joomla" {
		s.reason = model.ReasonInvalid
		return s, nil
	}
	s.signal = true
	s.httpStatus = resp.Status
	s.versionRaw = strings.TrimSpace(parsed.Version)
	if s.versionRaw == "" {
		s.reason = model.ReasonInvalid
		return s, nil
	}
	parsedVersion, err := version.Parse(s.versionRaw)
	if err != nil {
		s.reason = model.ReasonInvalid
		return s, nil
	}
	s.versionOK = true
	s.ver = parsedVersion
	return s, nil
}

func readLanguageSource(ctx context.Context, g Getter, path string) (sourceResult, error) {
	s := sourceResult{path: path, kind: "language"}
	resp, err := g.Get(ctx, path)
	if err != nil {
		if fatalFetchError(ctx, err) {
			return s, err
		}
		s.reason = model.ReasonRequestFailed
		return s, nil
	}
	if resp.Status != statusOK {
		s.reason = statusReason(resp.Status)
		return s, nil
	}
	if resp.Truncated {
		s.reason = model.ReasonInvalid
		return s, nil
	}

	lang, err := parseLanguageFile(resp.Body)
	if err != nil || strings.TrimSpace(lang.Author) != "Joomla! Project" {
		s.reason = model.ReasonInvalid
		return s, nil
	}
	s.signal = true
	s.httpStatus = resp.Status
	s.versionRaw = strings.TrimSpace(lang.Version)
	if s.versionRaw == "" {
		s.reason = model.ReasonInvalid
		return s, nil
	}
	parsedVersion, err := version.Parse(s.versionRaw)
	if err != nil {
		s.reason = model.ReasonInvalid
		return s, nil
	}
	s.versionOK = true
	s.ver = parsedVersion
	return s, nil
}

func buildCoreVersion(manifestSrc, langSrc sourceResult, all []sourceResult) model.Version {
	if manifestSrc.versionOK && langSrc.versionOK {
		evidence := []model.Evidence{evidenceFor(manifestSrc), evidenceFor(langSrc)}
		if manifestSrc.ver.Compare(langSrc.ver) == 0 {
			return exactVersion(manifestSrc.versionRaw, evidence)
		}
		if candidates, ok := knownLag(langSrc.ver); ok && containsVersion(manifestSrc.ver, candidates) {
			return exactVersion(manifestSrc.versionRaw, evidence)
		}
		return conflictVersion(manifestSrc.versionRaw, []string{manifestSrc.versionRaw, langSrc.versionRaw}, evidence)
	}
	if manifestSrc.versionOK {
		return exactVersion(manifestSrc.versionRaw, []model.Evidence{evidenceFor(manifestSrc)})
	}
	if langSrc.versionOK {
		evidence := []model.Evidence{evidenceFor(langSrc)}
		if langSrc.ver.Compare(version360) >= 0 {
			return exactVersion(langSrc.versionRaw, evidence)
		}
		if candidates, ok := knownLag(langSrc.ver); ok {
			return ambiguousVersion(langSrc.versionRaw, candidates, evidence)
		}
		return unknownVersion(model.ReasonInvalid)
	}
	return unknownVersion(combinedReason(all))
}

func evidenceFor(s sourceResult) model.Evidence {
	return model.Evidence{
		Kind:       s.kind,
		Path:       s.path,
		HTTPStatus: s.httpStatus,
		Value:      s.versionRaw,
	}
}

func exactVersion(raw string, evidence []model.Evidence) model.Version {
	return model.Version{
		Status:     model.VersionExact,
		Raw:        raw,
		Candidates: []string{raw},
		Evidence:   evidence,
	}
}

func ambiguousVersion(raw string, candidates []string, evidence []model.Evidence) model.Version {
	return model.Version{
		Status:     model.VersionAmbiguous,
		Raw:        raw,
		Candidates: append([]string{}, candidates...),
		Evidence:   evidence,
	}
}

func conflictVersion(raw string, candidates []string, evidence []model.Evidence) model.Version {
	return model.Version{
		Status:     model.VersionConflict,
		Raw:        raw,
		Candidates: uniqueStrings(candidates),
		Evidence:   evidence,
	}
}

func unknownVersion(reason string) model.Version {
	return model.Version{
		Status:     model.VersionUnknown,
		Candidates: []string{},
		Evidence:   []model.Evidence{},
		Reason:     reason,
	}
}

func uniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		found := false
		for _, existing := range out {
			if existing == value {
				found = true
				break
			}
		}
		if !found {
			out = append(out, value)
		}
	}
	return out
}

func statusReason(status int) string {
	switch {
	case status == statusUnauthorized || status == statusForbidden ||
		status == statusNotAcceptable || status == statusTooManyRequests:
		return model.ReasonBlocked
	case status == statusNotFound || status == statusGone ||
		(status >= statusMultipleChoices && status < 400):
		return model.ReasonNotFound
	case status >= statusInternalServerError:
		return model.ReasonRequestFailed
	default:
		return model.ReasonInvalid
	}
}

func combinedReason(results []sourceResult) string {
	priority := []string{
		model.ReasonBlocked,
		model.ReasonRequestFailed,
		model.ReasonInvalid,
		model.ReasonNotFound,
		model.ReasonNoSource,
	}
	for _, want := range priority {
		for _, result := range results {
			if result.reason == want {
				return want
			}
		}
	}
	return model.ReasonNoSource
}

func fatalFetchError(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, fetch.ErrRequestLimit) ||
		errors.Is(err, fetch.ErrTooManyFailures)
}

var version360 = mustParseVersion("3.6.0")

func mustParseVersion(s string) version.Version {
	v, err := version.Parse(s)
	if err != nil {
		panic(err)
	}
	return v
}

var languageLag = map[string][]string{
	"3.0.3": {"3.0.3", "3.0.4"},
	"3.1.0": {"3.1.0", "3.1.1"},
	"3.1.2": {"3.1.2", "3.1.3", "3.1.4"},
	"3.1.4": {"3.1.5", "3.1.6"},
	"3.2.3": {"3.2.3", "3.2.4", "3.2.5", "3.2.6", "3.2.7"},
	"3.3.1": {"3.3.1", "3.3.2", "3.3.3", "3.3.4", "3.3.5", "3.3.6"},
	"3.4.2": {"3.4.2", "3.4.3"},
	"3.4.3": {"3.4.4", "3.4.5", "3.4.6", "3.4.7", "3.4.8"},
	"3.5.0": {"3.5.0", "3.5.1"},
}

func knownLag(v version.Version) ([]string, bool) {
	for key, candidates := range languageLag {
		keyVersion, err := version.Parse(key)
		if err == nil && v.Compare(keyVersion) == 0 {
			return append([]string{}, candidates...), true
		}
	}
	return nil, false
}

func containsVersion(v version.Version, candidates []string) bool {
	for _, candidate := range candidates {
		parsed, err := version.Parse(candidate)
		if err == nil && v.Compare(parsed) == 0 {
			return true
		}
	}
	return false
}
