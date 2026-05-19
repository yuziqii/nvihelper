package main

import (
	"fmt"
	"os"

	"nvitop-helper/internal/ui"
)

func main() {
	if err := ui.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "nvitop-helper: %v\n", err)
		os.Exit(1)
	}
}