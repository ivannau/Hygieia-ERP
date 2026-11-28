package fixture

import "net/http"

func fail(w http.ResponseWriter) {
	http.Error(w, "boom", http.StatusBadRequest)
}
