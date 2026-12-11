// Command gitspend runs the local, Git-aware AI coding agent cost and waste analyzer CLI.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/voidvenom/gitspend/internal/cli"
)

func run(execFn func() error, errOut io.Writer) int {
	if err := execFn(); err != nil {
		_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
		return cli.ExitCode(err)
	}

	return 0
}

func main() {
	if code := run(cli.Execute, os.Stderr); code != 0 {
		os.Exit(code)
	}
}
