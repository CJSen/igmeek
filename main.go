package main

import (
	"os"

	"github.com/CJSen/igmeek/internal/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		os.Exit(cmd.ExitCode(err))
	}
}
