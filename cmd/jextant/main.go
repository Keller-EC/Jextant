// Command jextant scans Joomla sites for installed extensions and known vulnerabilities.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/Keller-EC/Jextant/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	// The first Ctrl+C cancels the context, the second one kills the process.
	context.AfterFunc(ctx, stop)
	err := cli.NewRootCommand(version).ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(cli.ExitCode(err))
	}
}
