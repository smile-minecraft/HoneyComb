// Command fakedaemon stands in for honeycombd in the Studio start tests: it
// prints its arguments the way a daemon reports how it was started.
package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	fmt.Println("honeycombd started with " + strings.Join(os.Args[1:], " "))
}
