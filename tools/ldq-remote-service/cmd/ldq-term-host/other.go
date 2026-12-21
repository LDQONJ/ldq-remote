//go:build !windows && !darwin

package main

import "fmt"

func main() {
	fmt.Println("ldq-term-host is only supported on Windows")
}
