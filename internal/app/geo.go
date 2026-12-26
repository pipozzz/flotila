package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Geo limits a web service to clients of some countries at the edge:
// Allow lists the only countries served, Deny the countries refused
// (one of them, ISO 3166-1 alpha-2 codes, upper case). Other clients get
// 403. The country comes from the client IP (TRUSTED_PROXIES apply) in
// the edge's country database (the edge job's geo_db_url, Edge page);
// an address the database does not know counts as no country: refused by
// an allow list, served by a deny list.
type Geo struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// MaxGeoCountries caps a list.
const MaxGeoCountries = 100

// countryCodes are the assigned ISO 3166-1 alpha-2 codes.
const countryCodes = "AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ " +
	"CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR " +
	"GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP " +
	"KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ " +
	"NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW " +
	"SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ " +
	"UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW"

var countrySet = func() map[string]bool {
	m := map[string]bool{}
	for _, c := range strings.Fields(countryCodes) {
		m[c] = true
	}
	return m
}()

// ValidCountry: c is an assigned ISO 3166-1 alpha-2 code (upper case).
func ValidCountry(c string) bool { return countrySet[c] }

// Edge is the rule as the edge gets it (service meta flotila_geo):
// "allow <CC> ..." or "deny <CC> ...", empty without one. Only valid
// codes are printed, so nothing else of the input reaches the Caddyfile.
func (g *Geo) Edge() string {
	if g == nil {
		return ""
	}
	mode, list := "allow", g.Allow
	if len(list) == 0 {
		mode, list = "deny", g.Deny
	}
	var cs []string
	for _, c := range list {
		if ValidCountry(c) {
			cs = append(cs, c)
		}
	}
	if len(cs) == 0 {
		return ""
	}
	return mode + " " + strings.Join(cs, " ")
}

func (sv *Service) normalizeGeo() {
	g := sv.Geo
	if g == nil {
		return
	}
	norm := func(l []string) []string {
		var out []string
		for _, c := range l {
			if c = strings.ToUpper(strings.TrimSpace(c)); c != "" && !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
		slices.Sort(out)
		return out
	}
	g.Allow, g.Deny = norm(g.Allow), norm(g.Deny)
	if len(g.Allow) == 0 && len(g.Deny) == 0 {
		sv.Geo = nil
	}
}

func (sv *Service) validateGeo(pre string) []error {
	g := sv.Geo
	if g == nil {
		return nil
	}
	pre += "geo: "
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 || sv.UDPPort != 0 {
		errs = append(errs, errors.New(pre+"needs a web service with a domain"))
	}
	switch {
	case len(g.Allow) > 0 && len(g.Deny) > 0:
		errs = append(errs, errors.New(pre+"allow or deny, not both"))
	case len(g.Allow) > MaxGeoCountries || len(g.Deny) > MaxGeoCountries:
		errs = append(errs, fmt.Errorf(pre+"at most %d countries", MaxGeoCountries))
	}
	for _, l := range [][]string{g.Allow, g.Deny} {
		for _, c := range l {
			if !ValidCountry(c) {
				errs = append(errs, fmt.Errorf(pre+"%q is not an ISO 3166-1 alpha-2 country code (e.g. DE, US)", c))
			}
		}
	}
	return errs
}

// GeoChanged: a's country rules differ from old's for some service (one
// added or changed; removing them needs nothing of the edge).
func GeoChanged(a, old *App) bool {
	for _, sv := range a.Services {
		e := sv.Geo.Edge()
		if e == "" {
			continue
		}
		if old == nil {
			return true
		}
		if p := old.Service(sv.Name); p == nil || p.Geo.Edge() != e {
			return true
		}
	}
	return false
}
