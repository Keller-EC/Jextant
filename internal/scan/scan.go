// Package scan runs the scan steps and builds the report.
package scan

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Keller-EC/Jextant/internal/fetch"
	"github.com/Keller-EC/Jextant/internal/joomla"
	"github.com/Keller-EC/Jextant/internal/model"
	"github.com/Keller-EC/Jextant/internal/target"
)

// Process exit codes for scan outcomes.
const (
	ExitOK        = 0
	ExitError     = 1
	ExitPartial   = 2
	ExitNotJoomla = 3
)

// Error is returned together with a report when a scan ends with a non-zero status.
type Error struct {
	Status string
	Code   int
	Err    error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Status
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error {
	return e.Err
}

// ExitCode returns the process exit code for the scan outcome.
func (e *Error) ExitCode() int {
	return e.Code
}

// Options configures a scan.
type Options struct {
	Version string
	Fetch   fetch.Options
	Now     func() time.Time
}

// Run performs the Joomla detection and core version scan.
// A nil report means the target address could not be parsed or the client
// could not be created. Non-zero scan outcomes return a report and *Error.
func Run(ctx context.Context, input string, opts Options) (*model.Report, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	started := now().UTC()

	tgt, err := target.Parse(input)
	if err != nil {
		return nil, fmt.Errorf("parse target: %w", err)
	}
	toolVersion := opts.Version
	if toolVersion == "" {
		toolVersion = "dev"
	}
	client, err := fetch.NewClient(tgt, toolVersion, opts.Fetch)
	if err != nil {
		return nil, fmt.Errorf("create HTTP client: %w", err)
	}

	report := &model.Report{
		Schema: model.SchemaVersion,
		Tool: model.Tool{
			Name:    "jextant",
			Version: toolVersion,
		},
		Target: model.Target{
			Input:   input,
			BaseURL: tgt.String(),
		},
		StartedAt: started,
		Joomla: model.Joomla{
			Signals: []string{},
			Version: unknownVersion(model.ReasonNoSource),
		},
		Coverage: model.Coverage{},
	}

	var signals joomla.Signals
	setSignals := func(s joomla.Signals) {
		signals = s
		report.Joomla.Signals = signals.List()
		report.Joomla.Detected = signals.Detected()
	}
	setSignals(signals)

	finish := func(status string, cause error) (*model.Report, error) {
		report.Status = status
		report.Target.BaseURL = client.Target().String()
		report.Coverage.Requests = client.Requests()
		report.FinishedAt = now().UTC()
		report.Joomla.Signals = signals.List()
		report.Joomla.Detected = signals.Detected()
		normalizeReport(report)

		switch status {
		case model.StatusOK:
			return report, nil
		case model.StatusNotJoomla:
			return report, newOutcomeError(status, ExitNotJoomla, "target is not Joomla", nil)
		case model.StatusBlocked:
			return report, newOutcomeError(status, ExitError, "site blocked the scanner", cause)
		case model.StatusUnreachable:
			return report, newOutcomeError(status, ExitError, "site is unreachable", cause)
		case model.StatusPartial:
			return report, newOutcomeError(status, ExitPartial, "scan stopped early", cause)
		case model.StatusInterrupted:
			return report, newOutcomeError(status, ExitPartial, "scan interrupted", cause)
		default:
			return report, newOutcomeError(status, ExitError, "scan failed", cause)
		}
	}

	homepage, err := client.Get(ctx, tgt.Entry())
	if err != nil {
		status, cause := classifyFetchError(ctx, err)
		switch status {
		case model.StatusBlocked:
			report.Joomla.Version = unknownVersion(model.ReasonBlocked)
		case model.StatusUnreachable:
			report.Joomla.Version = unknownVersion(model.ReasonRequestFailed)
		}
		return finish(status, cause)
	}
	report.Coverage.Pages = 1
	report.Target.TLSVerified = client.Target().HTTPS() && !opts.Fetch.Insecure

	if joomla.IsBlockedResponse(homepage) {
		report.Joomla.Version = unknownVersion(model.ReasonBlocked)
		return finish(model.StatusBlocked, fmt.Errorf("HTTP %d", homepage.Status))
	}
	setSignals(signals.Merge(joomla.ParseHTML(homepage.Body)))

	// Joomla in offline mode answers 503 with its own page, and its files stay
	// readable. An error page without Joomla signals is a broken server.
	serverError := homepage.Status >= 500
	if serverError && len(signals.List()) == 0 {
		report.Joomla.Version = unknownVersion(model.ReasonRequestFailed)
		return finish(model.StatusUnreachable, fmt.Errorf("HTTP %d", homepage.Status))
	}

	if err := locateBase(ctx, client, tgt, homepage.Body); err != nil {
		status, cause := classifyFetchError(ctx, err)
		return finish(status, cause)
	}

	if !signals.HasStrong() {
		adminResp, adminErr := client.Get(ctx, "administrator/")
		if adminErr != nil {
			status, cause := classifyFetchError(ctx, adminErr)
			if status == model.StatusInterrupted || status == model.StatusPartial || status == model.StatusBlocked {
				return finish(status, cause)
			}
		} else if !joomla.IsBlockedResponse(adminResp) && adminResp.Status < 500 {
			setSignals(signals.Merge(joomla.ParseHTML(adminResp.Body)))
		}
	}

	baseline, err := joomla.CheckBaseline(ctx, client)
	if err != nil {
		status, cause := classifyFetchError(ctx, err)
		return finish(status, cause)
	}
	report.Coverage.Soft404 = baseline.Soft404
	report.Coverage.XMLBlocked = baseline.XMLBlocked

	core, err := joomla.CheckCore(ctx, client)
	setSignals(signals.Merge(core.Signals))
	if core.Version.Status != "" {
		report.Joomla.Version = core.Version
	}
	if err != nil {
		status, cause := classifyFetchError(ctx, err)
		return finish(status, cause)
	}

	if signals.Detected() {
		return finish(model.StatusOK, nil)
	}
	if serverError {
		return finish(model.StatusUnreachable, fmt.Errorf("HTTP %d", homepage.Status))
	}
	return finish(model.StatusNotJoomla, nil)
}

// locateBase moves the client to the Joomla installation directory. The first
// page can be deeper than that: a multilingual site redirects "/" to "/en/",
// and users paste links to inner pages.
func locateBase(ctx context.Context, client *fetch.Client, entry target.Target, page []byte) error {
	current := client.Target()
	var bases []target.Target
	add := func(dir string) {
		base, err := current.Rebase(dir)
		if err != nil {
			return
		}
		for _, known := range bases {
			if known.Path() == base.Path() {
				return
			}
		}
		bases = append(bases, base)
	}
	if root, ok := joomla.InstallPath(page); ok {
		add(root)
	}
	add(current.Path())
	add(entry.Path())

	// The path from the page can be wrong behind a reverse proxy, so it is
	// checked when there is something else to try.
	if len(bases) > 1 {
		for _, base := range bases {
			if err := client.SetBase(base); err != nil {
				return err
			}
			found, err := joomla.HasCoreManifest(ctx, client)
			if err != nil || found {
				return err
			}
		}
	}
	return client.SetBase(bases[0])
}

func unknownVersion(reason string) model.Version {
	return model.Version{
		Status:     model.VersionUnknown,
		Candidates: []string{},
		Evidence:   []model.Evidence{},
		Reason:     reason,
	}
}

func normalizeReport(report *model.Report) {
	if report.Joomla.Signals == nil {
		report.Joomla.Signals = []string{}
	}
	if report.Joomla.Version.Candidates == nil {
		report.Joomla.Version.Candidates = []string{}
	}
	if report.Joomla.Version.Evidence == nil {
		report.Joomla.Version.Evidence = []model.Evidence{}
	}
}

func newOutcomeError(status string, code int, prefix string, cause error) *Error {
	err := errors.New(prefix)
	if cause != nil {
		err = fmt.Errorf("%s: %w", prefix, cause)
	}
	return &Error{Status: status, Code: code, Err: err}
}

func classifyFetchError(ctx context.Context, err error) (string, error) {
	if ctx.Err() != nil {
		return model.StatusInterrupted, ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return model.StatusInterrupted, err
	}
	if errors.Is(err, fetch.ErrRequestLimit) || errors.Is(err, fetch.ErrTooManyFailures) {
		return model.StatusPartial, err
	}
	var redirectErr *target.RedirectError
	if errors.As(err, &redirectErr) || errors.Is(err, fetch.ErrTooManyRedirects) {
		return model.StatusBlocked, err
	}
	return model.StatusUnreachable, err
}
