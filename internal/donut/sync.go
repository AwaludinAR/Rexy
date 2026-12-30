package donut

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

// sidPrefix marks the proxies that Sync made, so that it never changes others.
const (
	sidPrefix  = "donut_"
	sidIDChars = 12
)

type Status string

const (
	Created   Status = "created"
	Updated   Status = "updated"
	Unchanged Status = "unchanged"
	Skipped   Status = "skipped"
	Failed    Status = "failed"
)

type Result struct {
	Profile string
	Status  Status
	// SID is empty for a skipped profile.
	SID string
	// Reason says why a profile was skipped or failed.
	Reason string
}

type Options struct {
	// Profiles are the names or ids to sync. Empty means all.
	Profiles []string
	// Proxy returns the settings and rotation URL for the profile with this sid.
	Proxy func(ctx context.Context, sid string) (Proxy, error)
}

type Report struct {
	Results []Result
	// Unused are the names of proxies from Sync whose profile is gone.
	Unused []string
}

// step is what one profile needs. It has a proxy id if the proxy exists.
type step struct {
	profile Profile
	sid     string
	proxy   Proxy
	save    bool
	assign  bool
}

// Sync gives each profile a proxy of its own. It changes nothing if
// Options.Proxy fails for any of them.
func Sync(ctx context.Context, c *Client, opts Options) (Report, error) {
	profiles, err := c.Profiles(ctx)
	if err != nil {
		return Report{}, err
	}
	proxies, err := c.Proxies(ctx)
	if err != nil {
		return Report{}, err
	}
	selected, err := selectProfiles(profiles, opts.Profiles)
	if err != nil {
		return Report{}, err
	}

	byID := make(map[string]Proxy, len(proxies))
	bySID := make(map[string]Proxy)
	names := make(map[string]bool, len(proxies))
	for _, p := range proxies {
		byID[p.ID] = p
		names[p.Name] = true
		if sid := syncedSID(p); sid != "" {
			bySID[sid] = p
		}
	}

	var report Report
	var steps []step
	for _, profile := range selected {
		current, found := byID[profile.ProxyID]
		skip := func(reason string) {
			report.Results = append(report.Results, Result{Profile: profile.Name, Status: Skipped, Reason: reason})
		}
		switch {
		case profile.Temporary:
			skip("temporary")
			continue
		case profile.VPNID != "":
			skip("uses a VPN")
			continue
		case profile.ProxyID != "" && (!found || syncedSID(current) == ""):
			skip("has another proxy")
			continue
		}
		sid := profileSID(profile.ID)
		want, err := opts.Proxy(ctx, sid)
		if err != nil {
			return Report{}, err
		}
		existing, exists := bySID[sid]
		s := step{profile: profile, sid: sid, proxy: want}
		if exists {
			s.proxy.ID = existing.ID
			s.save = existing.Settings != want.Settings || existing.RotationURL != want.RotationURL
			// A copied profile starts with the proxy of the original.
			s.assign = existing.ID != profile.ProxyID
		} else {
			s.proxy.Name = proxyName(names, profile, sid)
			names[s.proxy.Name] = true
			s.save, s.assign = true, true
		}
		if profile.Running && (s.save || s.assign) {
			skip("is running; close it and sync again")
			continue
		}
		steps = append(steps, s)
	}

	for _, s := range steps {
		report.Results = append(report.Results, apply(ctx, c, s))
	}
	report.Unused = unused(profiles, bySID)
	return report, nil
}

func apply(ctx context.Context, c *Client, s step) Result {
	result := Result{Profile: s.profile.Name, SID: s.sid, Status: Unchanged}
	var err error
	switch {
	case s.proxy.ID == "":
		result.Status = Created
		s.proxy.ID, err = c.CreateProxy(ctx, s.proxy)
	case s.save:
		result.Status = Updated
		err = c.UpdateProxy(ctx, s.proxy)
	case s.assign:
		result.Status = Updated
	}
	if err == nil && s.assign {
		err = c.AssignProxy(ctx, s.profile.ID, s.proxy.ID)
	}
	if err != nil {
		result.Status, result.Reason = Failed, err.Error()
	}
	return result
}

func selectProfiles(profiles []Profile, wanted []string) ([]Profile, error) {
	if len(wanted) == 0 {
		return profiles, nil
	}
	var out []Profile
	seen := make(map[string]bool)
	for _, w := range wanted {
		found := false
		for _, p := range profiles {
			if p.ID != w && p.Name != w {
				continue
			}
			found = true
			if !seen[p.ID] {
				seen[p.ID] = true
				out = append(out, p)
			}
		}
		if !found {
			return nil, fmt.Errorf("Donut has no profile %q", w)
		}
	}
	return out, nil
}

func profileSID(profileID string) string {
	id := strings.ReplaceAll(profileID, "-", "")
	return sidPrefix + id[:min(len(id), sidIDChars)]
}

// syncedSID is empty for a proxy that Sync did not make.
func syncedSID(p Proxy) string {
	spec, err := grammar.Parse(p.Settings.Username)
	if err != nil || !strings.HasPrefix(spec.SID, sidPrefix) {
		return ""
	}
	return spec.SID
}

// proxyName avoids names in use, because Donut refuses a second proxy with the
// same one.
func proxyName(taken map[string]bool, profile Profile, sid string) string {
	name := "Rexy " + profile.Name
	if taken[name] {
		name += " " + strings.TrimPrefix(sid, sidPrefix)
	}
	return name
}

func unused(profiles []Profile, bySID map[string]Proxy) []string {
	known := make(map[string]bool, len(profiles))
	assigned := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		known[profileSID(p.ID)] = true
		assigned[p.ProxyID] = true
	}
	var out []string
	for sid, p := range bySID {
		if !known[sid] && !assigned[p.ID] {
			out = append(out, p.Name)
		}
	}
	slices.Sort(out)
	return out
}
