package main

import (
	"os"

	"github.com/lc-tyabuta/ccd-curfew/internal/app"
)

func main() {
	os.Exit(app.New().Run(os.Args[1:]))
}
