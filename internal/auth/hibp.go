package auth

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// BreachChecker asks the Have I Been Pwned range API whether a password
// appeared in a breach, by k-anonymity: only the first 5 hex characters of
// the password's SHA-1 leave the process; the API answers every suffix
// with that prefix (padded with fake ones) and the match happens here.
type BreachChecker struct {
	// Client makes the request (the caller's outbound guard and timeout).
	Client *http.Client
	// BaseURL: https://api.pwnedpasswords.com unless set (tests).
	BaseURL string
}

// HIBPURL is the range API's base address.
const HIBPURL = "https://api.pwnedpasswords.com"

// maxRangeBody bounds the API's answer (about 30 KiB in practice).
const maxRangeBody = 4 << 20

// Count returns how often the password appears in the breach corpus (0:
// never). Any error means unknown: the caller falls back to local rules.
func (c *BreachChecker) Count(ctx context.Context, pw string) (int, error) {
	sum := sha1.Sum([]byte(pw))
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	prefix, suffix := h[:5], h[5:]
	base := c.BaseURL
	if base == "" {
		base = HIBPURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/range/"+prefix, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Add-Padding", "true")
	req.Header.Set("User-Agent", "flotila")
	resp, err := c.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("breach check: HTTP %d", resp.StatusCode)
	}
	return ParseRange(io.LimitReader(resp.Body, maxRangeBody), suffix)
}

// ParseRange reads a range answer ("SUFFIX:COUNT" lines) and returns the
// count of suffix (35 upper-case hex characters); padding lines count 0.
func ParseRange(r io.Reader, suffix string) (int, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 256), 4096)
	for sc.Scan() {
		s, n, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
		if !ok || !strings.EqualFold(s, suffix) {
			continue
		}
		c, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil || c < 0 {
			return 0, fmt.Errorf("breach check: bad count")
		}
		return c, nil
	}
	return 0, sc.Err()
}
