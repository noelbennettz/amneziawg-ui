package dashboard

import (
	"amneziawg-web-ui/web-ui/api"
)

// formatBytes is the shared api.FormatBytes: the tiles round the same way
// as the cards and rows below them.
func formatBytes(v float64) string {
	return api.FormatBytes(v)
}

// formatRate is formatBytes per second.
func formatRate(v float64) string {
	return formatBytes(v) + "/s"
}
