package main

import (
	"os"

	opendart "github.com/PARKPARKWOO/dart-cli/cmd/opendart"
)

var version = "dev"

func main() { os.Exit(opendart.Execute(version)) }
