// Package money keeps monetary amounts as integer minor units plus a currency
// code. There is no float64 in the money path, and mixed-currency arithmetic
// fails instead of silently coercing.
//
// The number of minor digits is a deployment decision passed explicitly to
// Parse and Format, so the package never guesses whether a currency uses 0, 2,
// or 3 decimals.
package money

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Amount is a monetary value in minor units.
type Amount struct {
	Minor    int64
	Currency string
}

// Parse reads a decimal string with exactly minorDigits decimals.
func Parse(value, currency string, minorDigits uint8) (Amount, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "" {
		return Amount{}, errors.New("money: currency is required")
	}
	if minorDigits > 6 {
		return Amount{}, fmt.Errorf("money: minor digits %d out of range", minorDigits)
	}

	value = strings.TrimSpace(value)
	if value == "" {
		return Amount{}, errors.New("money: empty amount")
	}

	negative := strings.HasPrefix(value, "-")
	if negative {
		value = value[1:]
	}

	whole, fraction, hasFraction := strings.Cut(value, ".")
	if whole == "" {
		return Amount{}, fmt.Errorf("money: %q has no integer part", value)
	}
	if !hasFraction {
		fraction = ""
	}
	if !digitsOnly(whole) || !digitsOnly(fraction) {
		return Amount{}, fmt.Errorf("money: %q is not a decimal number", value)
	}
	if len(fraction) != int(minorDigits) {
		return Amount{}, fmt.Errorf("money: %q must have exactly %d decimal places for %s", value, minorDigits, currency)
	}

	minor, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return Amount{}, fmt.Errorf("money: parse %q: %w", value, err)
	}
	minor *= pow10(minorDigits)
	if minorDigits > 0 {
		fractionValue, err := strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return Amount{}, fmt.Errorf("money: parse %q: %w", value, err)
		}
		minor += fractionValue
	}
	if negative {
		minor = -minor
	}
	return Amount{Minor: minor, Currency: currency}, nil
}

// Format renders the amount with minorDigits decimals. minorDigits must match
// the precision the amount was captured with.
func (a Amount) Format(minorDigits uint8) string {
	minor := a.Minor
	negative := minor < 0
	if negative {
		minor = -minor
	}
	scale := pow10(minorDigits)
	whole := minor / scale

	var rendered string
	if minorDigits == 0 {
		rendered = strconv.FormatInt(whole, 10)
	} else {
		rendered = fmt.Sprintf("%d.%0*d", whole, minorDigits, minor%scale)
	}
	if negative {
		return "-" + rendered
	}
	return rendered
}

// Add returns the sum, refusing to mix currencies.
func (a Amount) Add(b Amount) (Amount, error) {
	if a.Currency != b.Currency {
		return Amount{}, fmt.Errorf("money: cannot add %s and %s", a.Currency, b.Currency)
	}
	return Amount{Minor: a.Minor + b.Minor, Currency: a.Currency}, nil
}

// Sub returns the difference, refusing to mix currencies.
func (a Amount) Sub(b Amount) (Amount, error) {
	if a.Currency != b.Currency {
		return Amount{}, fmt.Errorf("money: cannot subtract %s from %s", b.Currency, a.Currency)
	}
	return Amount{Minor: a.Minor - b.Minor, Currency: a.Currency}, nil
}

// Mul scales the amount by an integer quantity.
func (a Amount) Mul(quantity int64) Amount {
	return Amount{Minor: a.Minor * quantity, Currency: a.Currency}
}

// Neg returns the additive inverse.
func (a Amount) Neg() Amount { return Amount{Minor: -a.Minor, Currency: a.Currency} }

// IsZero reports whether the amount is exactly zero.
func (a Amount) IsZero() bool { return a.Minor == 0 }

// String renders "<minor> <currency>" for logs and tests.
func (a Amount) String() string { return fmt.Sprintf("%d %s", a.Minor, a.Currency) }

func digitsOnly(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func pow10(exponent uint8) int64 {
	result := int64(1)
	for i := uint8(0); i < exponent; i++ {
		result *= 10
	}
	return result
}
