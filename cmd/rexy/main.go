package main

import (
	"fmt"
	"os"

	"github.com/AwaludinAR/rexy/internal/cli"
)

func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "rexy:", err)
		os.Exit(1)
	}
}
