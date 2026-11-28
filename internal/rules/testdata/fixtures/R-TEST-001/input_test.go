package fixture

import (
	"net/http"
	"time"
)

func waits() {
	time.Sleep(time.Second)
	_, _ = http.Get("http://example.invalid")
}
