package fixture

import "os"

func read() string {
	return os.Getenv("FIXTURE")
}
