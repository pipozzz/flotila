package app

import (
	"errors"
	"strconv"
)

// MongoProfile turns on MongoDB's profiler at level 1: operations slower
// than SlowMS are written to each database's system.profile (a capped
// collection of 1 MB), which the Insights tab reads as slow operations.
// Rendered onto mongod's command line, so it covers every database of
// the server; changing it restarts mongod.
type MongoProfile struct {
	SlowMS int `json:"slowms"`
}

// MaxMongoSlowMS bounds profile.slowms (a minute).
const MaxMongoSlowMS = 60000

func (d *Database) validateMongoProfile() []error {
	p := d.Profile
	if p == nil {
		return nil
	}
	if d.Kind != "mongodb" {
		return []error{errors.New("profile: only for mongodb databases")}
	}
	if p.SlowMS < 1 || p.SlowMS > MaxMongoSlowMS {
		return []error{errors.New("profile.slowms: 1-" + strconv.Itoa(MaxMongoSlowMS) + " (milliseconds)")}
	}
	return nil
}

// MongoArgs is mongod's command line with the profiler and the params
// (nil without either: the image's own command).
func (d *Database) MongoArgs() []string {
	if d.Kind != "mongodb" {
		return nil
	}
	var out []string
	if d.Profile != nil {
		out = append(out, "--profile=1", "--slowms="+strconv.Itoa(d.Profile.SlowMS))
	}
	out = append(out, d.mongoParamArgs()...)
	if len(out) == 0 {
		return nil
	}
	return append([]string{"mongod"}, out...)
}
