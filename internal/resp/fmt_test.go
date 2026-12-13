package resp

import (
	"fmt"
	"strconv"
)

func fmtSprint(v any) string { return fmt.Sprint(v) }
func itoa(n int) string      { return strconv.Itoa(n) }
