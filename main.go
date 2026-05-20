package main

import (
	"fmt"
	"os"

	"nvihelper/internal/ui"
)

func main() {
	if err := ui.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "nvihelper: %v\n", err)
		os.Exit(1)
	}
}