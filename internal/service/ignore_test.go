package service_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/model"
	"github.com/obra/edition/internal/service"
)

func TestIgnoreRules(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)
	s := service.NewStreamService(d)
	now := time.Now().UTC()
	wired, other := seedFeed(t, d, "WIRED"), seedFeed(t, d, "Other")
	article := func(feed int64, title string) int64 {
		return seedArticle(t, d, feed, articleSpec{Title: title, PublishedAt: now})
	}
	old := article(wired, "Promo Codes today")
	keep := article(other, "Another perspective")
	cluster := seedCluster(t, d, "A promotion", now, old, keep)
	add := func(r service.IgnoreRule) {
		t.Helper()
		if err := s.AddIgnoreRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	add(service.IgnoreRule{Phrase: "  PROMO code ", FeedID: wired})
	add(service.IgnoreRule{Phrase: "promo code", FeedID: wired})
	future := article(wired, "Another promo code")
	elsewhere := article(other, "Promo code")
	saved := seedArticle(t, d, wired, articleSpec{Title: "Saved promo code", IsSaved: true, PublishedAt: now})
	single := article(other, "One post")
	add(service.IgnoreRule{ArticleID: single})
	add(service.IgnoreRule{Phrase: "datasette"})
	tag := seedTopic(t, d, "datasette", "Datasette & Python")
	urlOnly := article(other, "Release notes")
	execSeed(t, d, "UPDATE articles SET url='https://datasette.io/release' WHERE id=?", urlOnly)
	for _, id := range []int64{old, future, single, urlOnly} {
		if _, err := s.GetArticle(ctx, id); !errors.Is(err, service.ErrNotFound) {
			t.Fatalf("ignored %d: %v", id, err)
		}
	}
	for _, id := range []int64{keep, elsewhere, saved} {
		if _, err := s.GetArticle(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := s.GetSync(ctx, &now, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Full || snap.IgnoredIDs == nil || len(*snap.IgnoredIDs) != 4 || len(snap.Clusters) != 0 || snap.Sidebar.AllUnread != 3 {
		t.Fatalf("unexpected sync: %+v", snap)
	}
	for _, topic := range snap.Sidebar.Topics {
		if topic.ID == tag {
			t.Fatal("ignored topic leaked")
		}
	}
	page, err := s.GetStream(ctx, model.StreamQuery{Scope: "all", Filter: "all", Query: "promo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || slices.Contains(pageItemIDs(page), old) {
		t.Fatal("search leaked ignored posts")
	}
	rules, err := s.IgnoreRules(ctx)
	if err != nil || len(rules) != 3 {
		t.Fatalf("rules: %+v %v", rules, err)
	}
	for _, r := range rules {
		if err := s.RemoveIgnoreRule(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	snap, err = s.GetSync(ctx, &now, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Full || snap.IgnoredIDs == nil || len(*snap.IgnoredIDs) != 0 || !slices.Contains(snap.ActiveClusterIDs, cluster) {
		t.Fatal("removing rules did not restore original cluster")
	}
	if _, err := s.GetArticle(ctx, single); err != nil {
		t.Fatal(err)
	}
	for _, r := range []service.IgnoreRule{{Phrase: " "}, {ArticleID: saved}, {FeedID: 999, Phrase: "x"}, {ArticleID: single, Phrase: "x"}} {
		if !errors.Is(s.AddIgnoreRule(ctx, r), service.ErrInvalidInput) {
			t.Fatalf("accepted invalid rule %+v", r)
		}
	}
}
