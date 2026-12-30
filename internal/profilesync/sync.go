// Package profilesync gives each profile of another app its own proxy, session
// and change IP link.
package profilesync

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

// App is a program with profiles that each use one proxy.
type App interface {
	Profiles(ctx context.Context) ([]Profile, error)
	Proxies(ctx context.Context) ([]Proxy, error)
	CreateProxy(ctx context.Context, p Proxy) (id string, err error)
	// UpdateProxy changes everything but the name.
	UpdateProxy(ctx context.Context, p Proxy) error
	AssignProxy(ctx context.Context, profileID, proxyID string) error
}

type Profile struct {
	ID   string
	Name string
	// Key tells the profiles of an app apart and fits into a sid.
	Key     string
	ProxyID string
	Running bool
	// SkipReason, if set, says why this profile must be left alone.
	SkipReason string
}

type Proxy struct {
	ID       string
	Name     string
	Settings ProxySettings
	// PasswordHidden means that the app does not tell the password.
	PasswordHidden bool
}

type ProxySettings struct {
	// Protocol is a protocol of the upstream package.
	Protocol    string
	Host        string
	Port        uint16
	Username    string
	Password    string
	RotationURL string
}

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
	// SIDPrefix marks the proxies that Sync made, so that it never changes others.
	SIDPrefix string
	// Settings returns what the proxy with this sid needs.
	Settings func(ctx context.Context, sid string) (ProxySettings, error)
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
// Options.Settings fails for any of them.
func Sync(ctx context.Context, app App, opts Options) (Report, error) {
	profiles, err := app.Profiles(ctx)
	if err != nil {
		return Report{}, err
	}
	proxies, err := app.Proxies(ctx)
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
		if sid := opts.syncedSID(p); sid != "" {
			bySID[sid] = p
		}
	}

	busy := make(map[string]bool)
	for _, p := range profiles {
		if p.Running {
			busy[p.ProxyID] = true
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
		case profile.SkipReason != "":
			skip(profile.SkipReason)
			continue
		case profile.ProxyID != "" && (!found || opts.syncedSID(current) == ""):
			skip("has another proxy")
			continue
		}
		sid := opts.SIDPrefix + profile.Key
		want, err := opts.Settings(ctx, sid)
		if err != nil {
			return Report{}, err
		}
		existing, exists := bySID[sid]
		s := step{profile: profile, sid: sid, proxy: Proxy{Settings: want}}
		if exists {
			s.proxy.ID = existing.ID
			if existing.PasswordHidden {
				existing.Settings.Password = want.Password
				// It may have changed, but not while a running profile uses the proxy.
				s.save = !busy[existing.ID]
			}
			s.save = s.save || existing.Settings != want
			// A copied profile starts with the proxy of the original.
			s.assign = existing.ID != profile.ProxyID
		} else {
			s.proxy.Name = proxyName(names, profile)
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
		report.Results = append(report.Results, apply(ctx, app, s))
	}
	report.Unused = opts.unused(profiles, bySID)
	return report, nil
}

func apply(ctx context.Context, app App, s step) Result {
	result := Result{Profile: s.profile.Name, SID: s.sid, Status: Unchanged}
	var err error
	switch {
	case s.proxy.ID == "":
		result.Status = Created
		s.proxy.ID, err = app.CreateProxy(ctx, s.proxy)
	case s.save:
		result.Status = Updated
		err = app.UpdateProxy(ctx, s.proxy)
	case s.assign:
		result.Status = Updated
	}
	if err == nil && s.assign {
		err = app.AssignProxy(ctx, s.profile.ID, s.proxy.ID)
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
			return nil, fmt.Errorf("there is no profile %q", w)
		}
	}
	return out, nil
}

// syncedSID is empty for a proxy that Sync did not make.
func (o Options) syncedSID(p Proxy) string {
	spec, err := grammar.Parse(p.Settings.Username)
	if err != nil || !strings.HasPrefix(spec.SID, o.SIDPrefix) {
		return ""
	}
	return spec.SID
}

// proxyName avoids names in use, because some apps refuse a second proxy with
// the same one.
func proxyName(taken map[string]bool, profile Profile) string {
	name := "Rexy " + profile.Name
	if taken[name] {
		name += " " + profile.Key
	}
	return name
}

func (o Options) unused(profiles []Profile, bySID map[string]Proxy) []string {
	known := make(map[string]bool, len(profiles))
	assigned := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		known[o.SIDPrefix+p.Key] = true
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
