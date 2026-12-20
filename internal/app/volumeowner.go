package app

import (
	"strconv"
	"strings"
)

// VolumeOwner reads a dynamic host volume's name: the app (with the
// service and volume, App.VolumeName) or database (with its member,
// Database.MemberVolume) it belongs to. ok is false for a volume flotila
// did not name.
func VolumeOwner(name string) (owner, service, volume string, member int, isApp, ok bool) {
	base, found := strings.CutSuffix(name, "-data")
	if owner, rest, dotted := strings.Cut(name, "."); dotted {
		rest, found = strings.CutSuffix(rest, "-data")
		if !found || owner == "" || rest == "" {
			return "", "", "", 0, false, false
		}
		svc, vol, two := strings.Cut(rest, ".")
		if !two {
			svc, vol = "web", rest
		}
		if svc == "" || vol == "" || strings.Contains(vol, ".") {
			return "", "", "", 0, false, false
		}
		return owner, svc, vol, 0, true, true
	}
	if found && base != "" {
		return base, "", "", 0, false, true
	}
	// A replica's volume: <db>-data-<n>.
	i := strings.LastIndex(name, "-data-")
	if i <= 0 {
		return "", "", "", 0, false, false
	}
	n, err := strconv.Atoi(name[i+len("-data-"):])
	if err != nil || n < 1 {
		return "", "", "", 0, false, false
	}
	return name[:i], "", "", n, false, true
}
