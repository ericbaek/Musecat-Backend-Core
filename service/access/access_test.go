package access_test

import (
	"testing"
	"time"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/awards"
)

func TestCapabilityMatrix(t *testing.T) {
	for _, tc := range []struct {
		name                                                         string
		grants                                                       roles.Assignments
		level                                                        int
		benefit                                                      bool
		moderate, create, tools, issue, inspect, official, analytics bool
		radius                                                       int
	}{
		{"ordinary", roles.Assignments{}, 30, false, false, false, false, false, false, false, true, 100},
		{"admin", roles.Assignments{Admin: true}, 0, false, true, true, true, true, true, false, true, 300},
		{"moderator", roles.Assignments{Moderator: true}, 0, false, true, true, true, true, false, false, true, 300},
		{"designer", roles.Assignments{Designer: true}, 0, false, false, true, false, true, false, false, false, 100},
		{"owner", roles.Assignments{OwnedArcades: []string{"one"}}, 0, false, false, false, false, true, false, true, false, 100},
		{"supporter", roles.Assignments{}, 14, true, false, false, false, true, false, false, false, 300},
		{"supporter at analytics threshold", roles.Assignments{}, 15, true, false, false, false, true, false, false, true, 300},
		{"supporter below tools threshold", roles.Assignments{}, 29, true, false, false, false, true, false, false, true, 300},
		{"qualified supporter", roles.Assignments{}, 30, true, false, false, true, true, false, false, true, 300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := access.Principal{Assignments: tc.grants, Level: tc.level, Perks: awards.PerkStatus{Active: tc.benefit}}
			c := p.Capabilities(awards.LaunchAt, true)
			if c.Moderate != tc.moderate || c.CreateArcadeAccount != tc.create || c.GameTools != tc.tools ||
				c.IssueBotKey != tc.issue || c.InspectBotKeys != tc.inspect || c.OfficialAccount != tc.official ||
				c.ViewArcadeAnalytics != tc.analytics || c.VisitRadiusMeters != tc.radius || c.Supporter != tc.benefit ||
				c.Admin != p.Admin || c.Moderator != p.Moderator || c.Designer != p.Designer || c.FoundingApplicationsOpen {
				t.Fatalf("capabilities %+v", c)
			}
			if p.Capabilities(awards.LaunchAt, false).IssueBotKey {
				t.Fatal("key issued without a username")
			}
		})
	}
}

func TestNoticePermissionsKeepScopeAndAuthorshipSeparate(t *testing.T) {
	p := access.Principal{Assignments: roles.Assignments{OwnedArcades: []string{"a"}}}
	if !p.CanPostNotice("a", true) || p.CanPostNotice("b", false) || p.CanPostNotice("", false) ||
		!p.CanEditNotice("a", "", "me") || p.CanEditNotice("a", "other", "me") || p.CanEditNotice("b", "me", "me") {
		t.Fatal("owner permission crossed arcade or author boundaries")
	}
	p = access.Principal{Level: 30, Perks: awards.PerkStatus{Active: true}}
	if p.CanPostNotice("a", true) || !p.CanPostNotice("b", false) || !p.CanEditNotice("a", "me", "me") || p.CanEditNotice("a", "", "me") {
		t.Fatal("qualified author must retain edit access when an owner takes over")
	}
	p.Perks.Active = false
	if p.CanEditNotice("a", "me", "me") {
		t.Fatal("authorship alone must not grant access")
	}
}

func TestFoundingApplicationsStayClosedWhenSeasonalAwardsPause(t *testing.T) {
	t.Setenv(awards.PreviewEnv, "")
	t.Setenv(awards.DisableEnv, "off")
	p := access.Principal{}
	if !p.Capabilities(awards.LaunchAt.Add(-time.Nanosecond), true).FoundingApplicationsOpen ||
		p.Capabilities(awards.LaunchAt, true).FoundingApplicationsOpen {
		t.Fatal("launch cutoff changed while paused")
	}
}
