package aiorepo

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // GitHub runners may lack a zoneinfo database.
)

// Dates without a time zone are read as New York time.
var localTZ = mustLoadLocation("America/New_York")

func mustLoadLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

var (
	// "1" and "2" also accept padded months and days. Fractional seconds are
	// accepted without being named, and Z07:00 and Z0700 also accept "Z".
	dateLayouts = []string{
		"2006-1-2T15:04:05Z07:00",
		"2006-1-2T15:04:05Z0700",
		"2006-1-2T15:04Z07:00",
		"2006-1-2T15:04Z0700",
		"2006-1-2 15:04:05Z07:00",
		"2006-1-2 15:04:05Z0700",
		"2006-1-2 15:04:05 -0700",
		"2006-1-2 15:04:05 -0700 MST",
		time.RFC1123Z,
		time.RFC1123,
		"2006-1-2T15:04:05",
		"2006-1-2T15:04",
		"2006-1-2 15:04:05",
		"2006-1-2 15:04",
		"2006-1-2",
	}
	// Day-first and month-first fallbacks, tried on the date part only.
	dateOnlyLayouts = []string{"2006-01-02", "2006-02-01", "02-01-2006", "01-02-2006"}

	// Unix seconds or milliseconds. Nine or more digits, so a bare year such
	// as "2023" is not read as a time in 1970.
	unixTime = regexp.MustCompile(`^\d{9,}(\.\d+)?$`)
)

// parseDate reads the many date styles found in sources: ISO 8601 with or
// without zone, unpadded months and days, day-first dates, and unix times.
func parseDate(v any) (time.Time, error) {
	s := str(v)
	if unixTime.MatchString(s) {
		n, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return time.Time{}, err
		}
		if n >= 1e15 { // past the year 33000, and larger values overflow int64
			return time.Time{}, fmt.Errorf("date out of range: %q", s)
		}
		if n > 1e11 { // milliseconds
			n /= 1000
		}
		return time.Unix(int64(n), 0).In(localTZ), nil
	}

	for _, layout := range dateLayouts {
		if t, err := time.ParseInLocation(layout, s, localTZ); err == nil {
			return t.In(localTZ), nil
		}
	}

	datePart := s
	if i := strings.IndexAny(datePart, "T "); i >= 0 {
		datePart = datePart[:i]
	}
	for _, layout := range dateOnlyLayouts {
		if t, err := time.ParseInLocation(layout, datePart, localTZ); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported date format: %q", s)
}
