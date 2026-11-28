package example

import "github.com/ivannau/hygieia-erp/internal/kernel/errs"

var errBad error = errs.New(errs.KindInvalid, "bad", "not namespaced")
