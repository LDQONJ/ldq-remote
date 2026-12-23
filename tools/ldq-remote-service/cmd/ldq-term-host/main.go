//go:build windows

package main

import (
	"fmt"
	"os"
)

var daemonVersion = "dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "version", "-v", "--version":
		fmt.Printf("ldq-term-host %s\n", daemonVersion)
	case "daemon":
		err = runDaemon(os.Args[2:])
	case "attach":
		err = runAttach(os.Args[2:])
	case "new":
		err = runNew(os.Args[2:])
	case "list":
		err = runList()
	case "rename":
		err = runRename(os.Args[2:])
	case "kill":
		err = runKill(os.Args[2:])
	case "install-wt-profile":
		err = runInstallWTProfile()
	case "serve-ui":
		err = runServeUI(os.Args[2:])
	default:
		printUsage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ldq-term-host: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "用法: ldq-term-host <daemon|attach|new|list|rename|kill|install-wt-profile|serve-ui|version> [参数]")
}
