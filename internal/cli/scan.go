package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Keller-EC/Jextant/internal/fetch"
	"github.com/Keller-EC/Jextant/internal/model"
	"github.com/Keller-EC/Jextant/internal/scan"
)

func newScanCommand(version string) *cobra.Command {
	var (
		rate        float64
		concurrency int
		timeout     time.Duration
		maxRequests int
		proxy       string
		userAgent   string
		insecure    bool
	)

	cmd := &cobra.Command{
		Use:   "scan <url>",
		Short: "Scan a Joomla site and identify its core version",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if rate <= 0 {
				return errors.New("--rate must be greater than 0")
			}
			if concurrency <= 0 {
				return errors.New("--concurrency must be greater than 0")
			}
			if timeout <= 0 {
				return errors.New("--timeout must be greater than 0")
			}
			if maxRequests <= 0 {
				return errors.New("--max-requests must be greater than 0")
			}

			report, err := scan.Run(cmd.Context(), args[0], scan.Options{
				Version: version,
				Fetch: fetch.Options{
					Rate:        rate,
					Concurrency: concurrency,
					Timeout:     timeout,
					MaxRequests: maxRequests,
					UserAgent:   userAgent,
					Proxy:       proxy,
					Insecure:    insecure,
				},
			})
			if report != nil {
				if writeErr := writeScanReport(cmd.OutOrStdout(), report); writeErr != nil {
					return writeErr
				}
			}
			return err
		},
	}

	flags := cmd.Flags()
	flags.Float64Var(&rate, "rate", 5, "maximum requests per second")
	flags.IntVar(&concurrency, "concurrency", 4, "maximum simultaneous requests")
	flags.DurationVar(&timeout, "timeout", 10*time.Second, "timeout for one request")
	flags.IntVar(&maxRequests, "max-requests", 2000, "maximum requests per scan")
	flags.StringVar(&proxy, "proxy", "", "proxy URL (http, https, socks5)")
	flags.StringVar(&userAgent, "user-agent", "", "override the default User-Agent")
	flags.BoolVar(&insecure, "insecure", false, "skip TLS certificate verification")
	return cmd
}

func writeScanReport(w io.Writer, report *model.Report) error {
	lines := []string{
		fmt.Sprintf("Target    %s", report.Target.BaseURL),
		fmt.Sprintf("Status    %s", report.Status),
		fmt.Sprintf("Signals   %s", listOrNone(report.Joomla.Signals)),
		fmt.Sprintf("Version   %s", formatScanVersion(report.Joomla.Version)),
		fmt.Sprintf("Files     %s", listOrNone(evidencePaths(report.Joomla.Version.Evidence))),
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func listOrNone(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func evidencePaths(evidence []model.Evidence) []string {
	paths := make([]string, 0, len(evidence))
	for _, item := range evidence {
		paths = append(paths, item.Path)
	}
	return paths
}

func formatScanVersion(v model.Version) string {
	switch v.Status {
	case model.VersionExact:
		return fmt.Sprintf("exact    %s", v.Raw)
	case model.VersionAmbiguous:
		return fmt.Sprintf("ambiguous    %s -> %s", v.Raw, strings.Join(v.Candidates, ", "))
	case model.VersionConflict:
		return fmt.Sprintf("conflict    %s", strings.Join(v.Candidates, ", "))
	case model.VersionUnparsed:
		return fmt.Sprintf("unparsed    %s", v.Raw)
	case model.VersionUnknown:
		if v.Reason != "" {
			return fmt.Sprintf("unknown    %s", v.Reason)
		}
		return "unknown"
	default:
		if v.Status == "" {
			return "unknown"
		}
		return v.Status
	}
}
