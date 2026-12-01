package api

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// ByteUnits are binary steps of 1024, labelled the short way. Every byte
// figure the page shows - the server cards, the client rows, the monitoring
// tiles - goes through FormatBytes, so a total never disagrees with the sum
// of the figures below it by rounding alone.
var ByteUnits = []string{"B", "KB", "MB", "GB", "TB", "PB"}

// FormatBytes renders a byte count as "1.16 GB": two decimals from KB up,
// none for plain bytes.
func FormatBytes(v float64) string {
	if v < 0 {
		v = 0
	}
	i := 0
	for v >= 1024 && i < len(ByteUnits)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", v, ByteUnits[i])
	}
	return fmt.Sprintf("%.2f %s", v, ByteUnits[i])
}

// ByteSizeProblem is what ParseByteSize says about a value it cannot read. It
// is a sentence, not a code, because the dialog puts it in front of the
// operator as it stands (through the translation table).
const ByteSizeProblem = "use a size such as 500 MB or 50 GB, or 0 for no limit"

// byteSizePattern is a number with an optional unit: "40", "1.5", "500mb",
// "12 GiB". Spaces between the two are allowed, capitals are folded first.
var byteSizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(b|k|kb|kib|m|mb|mib|g|gb|gib|t|tb|tib)?$`)

// byteSizeScales are the multipliers behind those suffixes. They are binary,
// the same steps FormatBytes divides by, so "40 GB" comes back as "40.00 GB"
// and a limit the operator reads in the dialog can be typed back unchanged.
var byteSizeScales = map[string]float64{
	"": 1, "b": 1,
	"k": 1 << 10, "kb": 1 << 10, "kib": 1 << 10,
	"m": 1 << 20, "mb": 1 << 20, "mib": 1 << 20,
	"g": 1 << 30, "gb": 1 << 30, "gib": 1 << 30,
	"t": 1 << 40, "tb": 1 << 40, "tib": 1 << 40,
}

// ParseByteSize reads a traffic allowance as the operator types it - "50 GB",
// "500mb", "1.5 GiB", or a plain number of bytes - into a byte count. An empty
// value is 0, which every caller reads as "no limit"; anything else that does
// not parse comes back as ByteSizeProblem rather than as a silent zero, which
// would quietly leave a client unlimited.
func ParseByteSize(text string) (uint64, string) {
	cleaned := strings.ToLower(strings.TrimSpace(text))
	if cleaned == "" {
		return 0, ""
	}
	cleaned = strings.ReplaceAll(cleaned, " ", "")

	match := byteSizePattern.FindStringSubmatch(cleaned)
	if match == nil {
		return 0, ByteSizeProblem
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, ByteSizeProblem
	}
	value := math.Round(number * byteSizeScales[match[2]])
	if value < 0 || value > math.MaxUint64 {
		return 0, ByteSizeProblem
	}
	return uint64(value), ""
}
