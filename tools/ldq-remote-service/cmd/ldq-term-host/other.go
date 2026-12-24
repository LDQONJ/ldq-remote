//go:build !windows && !darwin && !linux

package main

import "fmt"

func main() {
	fmt.Println("ldq-term-host is only supported on Windows")
}
