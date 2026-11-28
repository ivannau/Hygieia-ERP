package example

import "fmt"

func check() error {
	return fmt.Errorf("boom")
}
