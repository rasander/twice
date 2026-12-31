package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/term"

	"github.com/rasander/twice/internal/ui"
)

var version = "dev"

func main() {
	path := os.Getenv("TWICE_CONFIG")
	if path == "" {
		path = "twice.yaml"
	}
	flag.StringVar(&path, "config", path, "host catalog path (or TWICE_CONFIG)")
	showVersion := flag.Bool("version", false, "print the installed version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "twice %s · single-host Docker Compose dashboard\n\nUsage: twice [--config PATH]\n", version)
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println("twice", version)
		return
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		fmt.Fprintln(os.Stderr, "twice needs an interactive terminal. Use a TTY, e.g. ssh -t.")
		os.Exit(1)
	}
	absolute, err := filepath.Abs(path)
	if err == nil {
		err = run(absolute)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Helpers

func run(path string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := []tea.ProgramOption{tea.WithContext(ctx)}
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		opts = append(opts, tea.WithColorProfile(colorprofile.Ascii))
	}
	_, err := tea.NewProgram(ui.New(ctx, path), opts...).Run()
	return err
}
