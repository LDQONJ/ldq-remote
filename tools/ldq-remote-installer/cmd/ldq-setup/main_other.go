//go:build !windows

package main

import "fmt"

func main() {
	fmt.Println("ldq-setup 仅支持 Windows")
}
