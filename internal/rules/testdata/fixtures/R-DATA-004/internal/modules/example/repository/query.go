package repository

func query() string {
	return "select id from example.record join billing.invoice on true"
}
