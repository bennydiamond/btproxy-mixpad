// Command gen writes the object file with btproxy.exe's version resource to a folder:
//
//	go run ./internal/winres/gen <version> cmd/btproxy
//
// The release workflow runs it before it builds for Windows. The file is not kept in the repository.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/yuzi-co/btproxy/internal/winres"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: gen <version> <folder>")
		os.Exit(2)
	}
	b, err := winres.Syso(os.Args[1])
	if err == nil {
		err = os.WriteFile(filepath.Join(os.Args[2], winres.FileName), b, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
