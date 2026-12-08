package statuspages_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// TestDomainStoreSurfacesDatabaseFailures is TestStoreSurfacesDatabaseFailures
// for the custom domains: every call hands a database failure back, named,
// instead of an empty answer or a not-found.
func TestDomainStoreSurfacesDatabaseFailures(t *testing.T) {
	s := statuspages.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, page := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	now := time.Now()
	for _, tc := range []struct {
		name, wantMsg string
		call          func() error
	}{
		{"GetDomain", "read status page domain: ", func() error { _, err := s.GetDomain(dead, org, page); return err }},
		{"UpsertDomain", "store status page domain: ", func() error {
			_, err := s.UpsertDomain(dead, org, page, "status.example.test", "tok")
			return err
		}},
		{"DeleteDomain", "delete status page domain: ", func() error { return s.DeleteDomain(dead, org, page) }},
		{"SaveDomainCheck", "save status page domain check: ", func() error {
			_, err := s.SaveDomainCheck(dead, statuspages.Domain{OrgID: org, PageID: page, Domain: "status.example.test"}, nil)
			return err
		}},
		{"DueDomains", "list due status page domains: ", func() error { _, err := s.DueDomains(dead, now, now, 10); return err }},
		{"DomainClaims", "list status page domain claims: ", func() error { _, err := s.DomainClaims(dead, now); return err }},
		{"PublishedPageByDomain", "find published status page by domain: ", func() error {
			_, err := s.PublishedPageByDomain(dead, "status.example.test", page)
			return err
		}},
		{"PublishedLogoByDomain", "read published status page logo by domain: ", func() error {
			_, err := s.PublishedLogoByDomain(dead, "status.example.test", page)
			return err
		}},
	} {
		err := tc.call()
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) || errors.Is(err, statuspages.ErrNotFound) {
			t.Errorf("%s = %v, want the failure named %q", tc.name, err, tc.wantMsg)
		}
	}
}
