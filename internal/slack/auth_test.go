package slackclient

import (
	"testing"
)

func TestSaveAndLoadToken(t *testing.T) {
	dir := t.TempDir()
	store := NewTokenStore(dir)

	token := Token{
		AccessToken: "xoxc-test-token",
		Cookie:      "xoxd-test-cookie",
		TeamID:      "T123",
		TeamName:    "Acme",
	}

	if err := store.Save(token); err != nil {
		t.Fatal(err)
	}

	got, err := store.Load("T123")
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken != "xoxc-test-token" {
		t.Errorf("expected access token 'xoxc-test-token', got %q", got.AccessToken)
	}
	if got.Cookie != "xoxd-test-cookie" {
		t.Errorf("expected cookie 'xoxd-test-cookie', got %q", got.Cookie)
	}
	if got.TeamName != "Acme" {
		t.Errorf("expected team name 'Acme', got %q", got.TeamName)
	}
}

func TestLoadTokenNotFound(t *testing.T) {
	dir := t.TempDir()
	store := NewTokenStore(dir)

	_, err := store.Load("nonexistent")
	if err == nil {
		t.Error("expected error for missing token")
	}
}

func TestListTokens(t *testing.T) {
	dir := t.TempDir()
	store := NewTokenStore(dir)

	store.Save(Token{AccessToken: "t1", Cookie: "c1", TeamID: "T1", TeamName: "Team 1"})
	store.Save(Token{AccessToken: "t2", Cookie: "c2", TeamID: "T2", TeamName: "Team 2"})

	tokens, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 2 {
		t.Errorf("expected 2 tokens, got %d", len(tokens))
	}
}

func TestTokenRoundTripIncludesDomainAndUserID(t *testing.T) {
	dir := t.TempDir()
	s := NewTokenStore(dir)
	in := Token{AccessToken: "xoxc-1", Cookie: "xoxd-1", Domain: "acme", TeamID: "T1", TeamName: "Acme", UserID: "U123"}
	if err := s.Save(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("T1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Domain != "acme" {
		t.Errorf("Domain = %q, want acme", got.Domain)
	}
	if got.UserID != "U123" {
		t.Errorf("UserID = %q, want U123", got.UserID)
	}
}
