package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/store"
)

// Database servers of shared storage that flotila makes in a cloud account:
// the machine is created in the cluster's private network and runs the join
// command at its first boot. What a person would have to know (network,
// image, SSH keys, a sensible size) is worked out from the account.

const (
	// Label and name prefix of these servers in the account; no autoscaling
	// group may have the name, so the autoscaler never touches them.
	storageCloudGroup = "flotila-storage"
	storageInstallFor = 15 * time.Minute
	storageBootFor    = time.Hour // the join token's life
)

// How long a new machine may take to get its private address (tests: less).
var storageAddressFor, storageAddressEvery = 2 * time.Minute, 3 * time.Second

type storageCloudChoice struct {
	Cloud    string `json:"cloud"`
	Location string `json:"location"`
	Type     string `json:"type"`
}

// storageCloudOffer is what an account has for these servers, the same for
// every provider.
type storageCloudOffer struct {
	Provider  string              `json:"provider"`
	Network   string              `json:"network"` // the cluster's, by name
	Locations []storageCloudPlace `json:"locations"`
	Location  string              `json:"location"` // suggested
	Types     []storageCloudType  `json:"types"`    // cheapest first
	SSHKeys   []string            `json:"ssh_keys"` // names; all of them get access

	network string
	keys    []string
	images  map[string]string // architecture -> image
	use     cloudUse
}

type storageCloudPlace struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Nodes: of the cluster's servers, how many are here.
	Nodes int `json:"nodes,omitempty"`
}

type storageCloudType struct {
	Name     string  `json:"name"`
	Cores    int     `json:"cores"`
	MemoryGB float64 `json:"memory_gb"`
	DiskGB   int     `json:"disk_gb"`
	// Monthly price per location it is sold in, and its currency.
	Prices   map[string]float64 `json:"prices"`
	Currency string             `json:"currency"`
	arch     string
}

// storageCloud makes one provider's machines.
type storageCloud interface {
	offer(ctx context.Context, cluster []string) (*storageCloudOffer, error)
	create(ctx context.Context, name, userData string, o *storageCloudOffer, c storageCloudChoice) (*autoscale.Server, error)
	address(ctx context.Context, id string, o *storageCloudOffer) (string, error)
	remove(ctx context.Context, id string) error
}

// cloudUse is what a machine is for: the group its label and name carry and
// the smallest size that makes sense.
type cloudUse struct {
	group    string
	cores    int
	memoryGB float64
}

// forStorage: enough for Postgres under Patroni.
var forStorage = cloudUse{storageCloudGroup, 2, 4}

func (u cloudUse) fits(cores int, memoryGB float64, diskGB int) bool {
	return cores >= u.cores && memoryGB >= u.memoryGB && diskGB >= 20
}

func (u cloudUse) String() string {
	return fmt.Sprintf("%d CPUs and %g GB of memory", u.cores, u.memoryGB)
}

func storageCloudOf(a *store.CloudAccount, use cloudUse) storageCloud {
	if a.Provider == "digitalocean" {
		return doStorage{&autoscale.DigitalOcean{Token: a.Token}, use}
	}
	return hetznerStorage{&autoscale.Hetzner{Token: a.Token}, use}
}

// errNotClusterCloud: the account has no network the cluster is in.
var errNotClusterCloud = errors.New("no private network of this account has the cluster's servers in it: choose the account the cluster runs in, or add a machine of your own")

// holdsCluster: all of the cluster's servers are in the network's range.
func holdsCluster(ipRange string, cluster []string) bool {
	p, err := netip.ParsePrefix(ipRange)
	if err != nil || len(cluster) == 0 {
		return false
	}
	return !slices.ContainsFunc(cluster, func(a string) bool {
		ip, err := netip.ParseAddr(a)
		return err != nil || !p.Contains(ip)
	})
}

// finish drops types no location sells, sorts them by price and suggests the
// location with most of the cluster's servers: every write of a shared volume
// waits for both database servers.
func (o *storageCloudOffer) finish() (*storageCloudOffer, error) {
	here := func(l string) bool {
		return slices.ContainsFunc(o.Locations, func(p storageCloudPlace) bool { return p.Name == l })
	}
	types := []storageCloudType{}
	for _, t := range o.Types {
		maps.DeleteFunc(t.Prices, func(l string, _ float64) bool { return !here(l) })
		if len(t.Prices) > 0 && o.images[t.arch] != "" {
			types = append(types, t)
		}
	}
	low := func(t storageCloudType) float64 { return slices.Min(slices.Collect(maps.Values(t.Prices))) }
	slices.SortStableFunc(types, func(a, b storageCloudType) int {
		if x, y := low(a), low(b); x != y {
			if x < y {
				return -1
			}
			return 1
		}
		if a.MemoryGB != b.MemoryGB { // the same price: more for it
			return cmp.Compare(b.MemoryGB, a.MemoryGB)
		}
		return strings.Compare(a.Name, b.Name)
	})
	o.Types = types
	if len(o.Locations) == 0 || len(types) == 0 {
		return nil, fmt.Errorf("the account offers no server with %s in the cluster's network", o.use)
	}
	slices.SortStableFunc(o.Locations, func(a, b storageCloudPlace) int { return b.Nodes - a.Nodes })
	o.Location = o.Locations[0].Name
	return o, nil
}

// check answers why c cannot be made.
func (o *storageCloudOffer) check(c storageCloudChoice) error {
	if !slices.ContainsFunc(o.Locations, func(p storageCloudPlace) bool { return p.Name == c.Location }) {
		return fmt.Errorf("location: %q is not one the cluster's network reaches", c.Location)
	}
	t := o.typeOf(c.Type)
	if t == nil {
		return fmt.Errorf("type: %q is not offered, or has less than %s", c.Type, o.use)
	}
	if _, ok := t.Prices[c.Location]; !ok {
		return fmt.Errorf("type: %s is not sold in %s", c.Type, c.Location)
	}
	return nil
}

func (o *storageCloudOffer) typeOf(name string) *storageCloudType {
	if i := slices.IndexFunc(o.Types, func(t storageCloudType) bool { return t.Name == name }); i >= 0 {
		return &o.Types[i]
	}
	return nil
}

// ---------- Hetzner ----------

type hetznerStorage struct {
	c   *autoscale.Hetzner
	use cloudUse
}

func (h hetznerStorage) offer(ctx context.Context, cluster []string) (*storageCloudOffer, error) {
	a, err := h.c.Options(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(a.Networks, func(n autoscale.Network) bool { return holdsCluster(n.IPRange, cluster) })
	if i < 0 {
		return nil, errNotClusterCloud
	}
	places, err := h.c.Places(ctx, cluster)
	if err != nil {
		return nil, err
	}
	net := a.Networks[i]
	o := &storageCloudOffer{use: h.use, Provider: "hetzner", Network: net.Name, network: net.ID, images: map[string]string{}, SSHKeys: []string{}}
	for _, l := range a.Locations {
		if slices.Contains(net.Zones, l.NetworkZone) {
			o.Locations = append(o.Locations, storageCloudPlace{Name: l.Name, Title: l.City, Nodes: places[l.Name]})
		}
	}
	for _, name := range []string{"ubuntu-24.04", "debian-13", "debian-12"} { // the last one found
		for _, im := range a.Images {
			for _, arch := range im.Architectures {
				if im.Name == name {
					o.images[arch] = name
				}
			}
		}
	}
	for _, t := range a.ServerTypes {
		if !t.Deprecated && h.use.fits(t.Cores, t.Memory, t.Disk) {
			o.Types = append(o.Types, storageCloudType{Name: t.Name, Cores: t.Cores, MemoryGB: t.Memory, DiskGB: t.Disk, Prices: maps.Clone(t.Prices), Currency: "EUR", arch: t.Architecture})
		}
	}
	for _, k := range a.SSHKeys {
		o.SSHKeys, o.keys = append(o.SSHKeys, k.Name), append(o.keys, k.Name)
	}
	return o.finish()
}

func (h hetznerStorage) create(ctx context.Context, name, userData string, o *storageCloudOffer, c storageCloudChoice) (*autoscale.Server, error) {
	var pg int64
	if h.use == forStorage { // one broken machine must not take both database servers
		var err error
		if pg, err = h.c.SpreadGroup(ctx, h.use.group); err != nil {
			return nil, fmt.Errorf("placement group: %w", err)
		}
	}
	return h.c.Create(ctx, h.use.group, name, userData, autoscale.Template{PlacementGroup: pg,
		ServerTypes: []string{c.Type}, Location: c.Location,
		Image: o.images[o.typeOf(c.Type).arch], Network: o.network, SSHKeys: o.keys})
}

func (h hetznerStorage) address(ctx context.Context, id string, o *storageCloudOffer) (string, error) {
	return h.c.PrivateIP(ctx, id, o.network)
}
func (h hetznerStorage) remove(ctx context.Context, id string) error { return h.c.Delete(ctx, id) }

// ---------- DigitalOcean ----------

type doStorage struct {
	c   *autoscale.DigitalOcean
	use cloudUse
}

func (d doStorage) offer(ctx context.Context, cluster []string) (*storageCloudOffer, error) {
	a, err := d.c.Options(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(a.VPCs, func(v autoscale.DOVPC) bool { return holdsCluster(v.IPRange, cluster) })
	if i < 0 {
		return nil, errNotClusterCloud
	}
	vpc := a.VPCs[i] // of one region
	o := &storageCloudOffer{use: d.use, Provider: "digitalocean", Network: vpc.Name, network: vpc.ID, images: map[string]string{}, SSHKeys: []string{}}
	for _, r := range a.Regions {
		if r.Slug == vpc.Region && r.Available {
			o.Locations = append(o.Locations, storageCloudPlace{Name: r.Slug, Title: r.Name, Nodes: len(cluster)})
		}
	}
	for _, name := range []string{"ubuntu-24-04-x64", "debian-13-x64", "debian-12-x64"} {
		if slices.ContainsFunc(a.Images, func(im autoscale.DOImage) bool {
			return im.Slug == name && (len(im.Regions) == 0 || slices.Contains(im.Regions, vpc.Region))
		}) {
			o.images[""] = name
		}
	}
	for _, t := range a.Sizes {
		if t.Available && d.use.fits(t.VCPUs, t.Memory, t.Disk) {
			p := map[string]float64{}
			for _, r := range t.Regions {
				p[r] = t.PriceMonthly
			}
			o.Types = append(o.Types, storageCloudType{Name: t.Slug, Cores: t.VCPUs, MemoryGB: t.Memory, DiskGB: t.Disk, Prices: p, Currency: "USD"})
		}
	}
	for _, k := range a.SSHKeys {
		o.SSHKeys, o.keys = append(o.SSHKeys, k.Name), append(o.keys, k.ID)
	}
	return o.finish()
}

func (d doStorage) create(ctx context.Context, name, userData string, o *storageCloudOffer, c storageCloudChoice) (*autoscale.Server, error) {
	return d.c.Create(ctx, d.use.group, name, userData, autoscale.DOTemplate{Sizes: []string{c.Type}, Region: c.Location, Image: o.images[""], VPC: o.network, SSHKeys: o.keys})
}

func (d doStorage) address(ctx context.Context, id string, _ *storageCloudOffer) (string, error) {
	return d.c.PrivateIP(ctx, id)
}
func (d doStorage) remove(ctx context.Context, id string) error {
	return d.c.Delete(ctx, d.use.group, id)
}

// ---------- API ----------

// GET /api/shared-storage/clouds/{name} (admin): where and of what size the
// cloud account can make a database server for this cluster.
func (s *Server) storageCloudOffer(w http.ResponseWriter, r *http.Request) {
	s.cloudOffer(w, r, forStorage)
}

func (s *Server) cloudOffer(w http.ResponseWriter, r *http.Request, use cloudUse) {
	a := s.loadCloud(w, r)
	if a == nil {
		return
	}
	cluster, err := s.clusterServers()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	o, err := storageCloudOf(a, use).offer(ctx, cluster)
	if err != nil {
		storageCloudErr(w, a, err)
		return
	}
	writeJSON(w, o)
}

// storageCloudErr: a refusal of the provider's API or of offer.
func storageCloudErr(w http.ResponseWriter, a *store.CloudAccount, err error) {
	var ae *autoscale.APIError
	if errors.As(err, &ae) || errors.Is(err, context.DeadlineExceeded) {
		cloudErr(w, a.Provider, err)
		return
	}
	httpErr(w, 422, fmt.Errorf("cloud: %w", err))
}

// storageUserData is what the machine runs at its first boot. The private
// network and flotila's document of the server may be there a little later
// than the machine, and apt may be busy: the command is safe to repeat.
func storageUserData(js store.JoinSettings, joinIP, token, name string) string {
	return "#!/bin/sh\n# flotila: a database server of shared storage.\nexec >>/var/log/flotila-storage.log 2>&1\n" +
		"f=/root/flotila-storage-server.sh\ni=0\nwhile [ $i -lt 40 ]; do\n\ti=$((i + 1))\n" +
		"\tcurl -fsSL --retry 5 " + shQuote(js.StorageScript) + " -o $f && sh $f --join " + shQuote(joinIP) + " --join-token " + shQuote(token) +
		" --pin " + shQuote(js.Pin) + " --name " + shQuote(name) + " && rm -f $f && exit 0\n\tsleep 15\ndone\nexit 1\n"
}

// createStorageServer makes the machine, waits for its private address and
// takes it in. Whatever fails before that deletes the machine again.
func (s *Server) createStorageServer(w http.ResponseWriter, r *http.Request, rec *store.SharedStorage, c storageCloudChoice) {
	a, err := s.store.GetCloud(c.Cloud)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 422, fmt.Errorf("cloud: no cloud account %q", c.Cloud))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	js, cluster, ok := s.storageJoin(w)
	if !ok {
		return
	}
	// Not cut off by a closed browser: a machine must not be left behind.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), storageAddressFor+time.Minute)
	defer cancel()
	cl := storageCloudOf(a, forStorage)
	o, err := cl.offer(ctx, cluster)
	if err == nil {
		err = o.check(c)
	}
	if err != nil {
		storageCloudErr(w, a, err)
		return
	}
	name, ok := s.newStorageName(w, rec)
	if !ok {
		return
	}
	now := time.Now()
	token, _, err := joinCredential(js, storageJoinSubject+name, storageBootFor, now)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	machine := storageCloudGroup + "-" + strings.TrimPrefix(name, "storage-") + "-" + rec.Setup[:min(4, len(rec.Setup))]
	m, err := cl.create(ctx, machine, storageUserData(js, cluster[0], token, name), o, c)
	if err != nil {
		storageCloudErr(w, a, redactSecretsAPI(err, token, a.Token))
		return
	}
	undo := func() string {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
		defer cancel()
		if err := cl.remove(ctx, m.ID); err != nil {
			slog.Error("shared storage: deleting an unused machine", "machine", machine, "id", m.ID, "err", redactSecrets(err, token, a.Token))
			return fmt.Sprintf("; delete the server %s in %s yourself: that failed, too", machine, a.Name)
		}
		return "; the server was deleted again"
	}
	ip, err := storageAddress(ctx, cl, m.ID, o)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("%s: %w%s", machine, redactSecrets(err, token, a.Token), undo()))
		return
	}
	h := store.StorageHost{Name: name, Address: ip, AddedBy: who(r).Name, AddedAt: now.UTC(),
		Machine: &store.StorageMachine{Cloud: a.Name, Provider: a.Provider, ID: m.ID, Name: machine, Type: c.Type, Location: c.Location}}
	if !s.saveStorageHosts(w, rec, append(slices.Clone(rec.Hosts), h), who(r).Name) {
		undo()
		return
	}
	// The machine asks again until its document is there; the loop writes it
	// if this does not.
	if rec, _, err = s.shared(true); rec != nil {
		err = s.syncStorageServers(rec, time.Now())
	}
	if err != nil {
		slog.Warn("shared storage: the new server's settings", "name", name, "err", err)
	}
	slog.Info("shared storage: database server made", "name", name, "address", ip, "cloud", a.Name, "machine", machine, "by", who(r).Name)
	writeJSON(w, map[string]any{"name": name, "address": ip, "machine": h.Machine})
}

func storageAddress(ctx context.Context, cl storageCloud, id string, o *storageCloudOffer) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, storageAddressFor)
	defer cancel()
	t := time.NewTicker(storageAddressEvery)
	defer t.Stop()
	var last error
	for {
		ip, err := cl.address(ctx, id, o)
		if a, perr := netip.ParseAddr(ip); err == nil && perr == nil && a.Is4() {
			return a.String(), nil
		}
		if err != nil && ctx.Err() == nil {
			last = err
		}
		select {
		case <-ctx.Done():
			return "", errors.Join(errors.New("it got no address in the private network"), last)
		case <-t.C:
		}
	}
}

// redactSecretsAPI keeps an APIError in the chain, for its status.
func redactSecretsAPI(err error, secrets ...string) error {
	r := redactSecrets(err, secrets...)
	var ae *autoscale.APIError
	if r != err && errors.As(err, &ae) {
		return &autoscale.APIError{Provider: ae.Provider, Status: ae.Status, Code: ae.Code, Message: redactSecrets(errors.New(ae.Message), secrets...).Error()}
	}
	return r
}

// removeStorageMachine deletes the machine of a server that never came up;
// one with a database stays, with its data.
func (s *Server) removeStorageMachine(ctx context.Context, m *store.StorageMachine) error {
	a, err := s.store.GetCloud(m.Cloud)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return storageCloudOf(a, forStorage).remove(ctx, m.ID)
}
