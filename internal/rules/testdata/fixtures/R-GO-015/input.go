package fixture

import "os"

func discard() {
	_ = os.Remove("missing")
}
