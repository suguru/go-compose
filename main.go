// Command go-compose runs Compose services in local Linux guests.
package main

import (
	"os"

	"github.com/suguru/go-compose/internal/cli"
)

func main() { os.Exit(cli.Run(os.Args[1:])) }
