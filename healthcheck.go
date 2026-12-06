package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

// healthcheckPath is the one endpoint that answers without credentials; the
// container's health check is why it exists.
const healthcheckPath = "/status"

// healthcheck asks the panel's own /status over loopback and reports whether it
// answered. It is a subcommand rather than a shell line in the Dockerfile
// because the scheme depends on how the panel is served: with TLS on, a plain
// wget against the panel can only ever fail, and the image has no curl to fall
// back on.
//
// The certificate is not verified: the connection is to 127.0.0.1, the
// certificate is either self-signed or issued for a public name, and a check
// that depends on DNS and a CA is a check that fails for reasons that are not
// the container's health.
func healthcheck(w io.Writer) error {
	port := 54845
	if raw := os.Getenv("WEB_UI_PORT"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > 65535 {
			return fmt.Errorf("WEB_UI_PORT %q is not a port", raw)
		}
		port = parsed
	}

	scheme := "http"
	if mode := os.Getenv("WEB_UI_TLS_MODE"); mode != "" && mode != "off" {
		scheme = "https"
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	url := fmt.Sprintf("%s://127.0.0.1:%d%s", scheme, port, healthcheckPath)
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return fmt.Errorf("%s answered an empty body", url)
	}

	fmt.Fprintf(w, "%s: %s", url, body)

	return nil
}
