package money

import "testing"

func TestParseAndFormat(t *testing.T) {
	amount, err := Parse("1234.56", "idr", 2)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if amount.Minor != 123456 {
		t.Fatalf("minor = %d, want 123456", amount.Minor)
	}
	if amount.Currency != "IDR" {
		t.Fatalf("currency = %q, want IDR", amount.Currency)
	}
	if got := amount.Format(2); got != "1234.56" {
		t.Fatalf("format = %q, want 1234.56", got)
	}
}

func TestParseWholeCurrency(t *testing.T) {
	amount, err := Parse("1500", "IDR", 0)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if amount.Minor != 1500 {
		t.Fatalf("minor = %d, want 1500", amount.Minor)
	}
	if got := amount.Format(0); got != "1500" {
		t.Fatalf("format = %q, want 1500", got)
	}
}

func TestParseRejectsWrongPrecision(t *testing.T) {
	if _, err := Parse("1234.5", "IDR", 2); err == nil {
		t.Fatal("want an error for a value with fewer decimals than the currency")
	}
	if _, err := Parse("1234", "IDR", 2); err == nil {
		t.Fatal("want an error for a value with no decimals")
	}
}

func TestAddRejectsCurrencyMismatch(t *testing.T) {
	idr := Amount{Minor: 100, Currency: "IDR"}
	usd := Amount{Minor: 100, Currency: "USD"}
	if _, err := idr.Add(usd); err == nil {
		t.Fatal("want an error when adding IDR and USD")
	}
}

func TestFormatNegative(t *testing.T) {
	amount := Amount{Minor: -5, Currency: "IDR"}
	if got := amount.Format(2); got != "-0.05" {
		t.Fatalf("format = %q, want -0.05", got)
	}
}
