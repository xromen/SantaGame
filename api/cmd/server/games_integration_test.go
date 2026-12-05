package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateInviteAcceptIsIdempotentAndKeepsPrivateDataHidden(t *testing.T) {
	a := newIntegrationApp(t)
	creatorID := seedTestUser(t, a, "creator@example.test", true)
	guestID := seedTestUser(t, a, "guest@example.test", true)
	outsiderID := seedTestUser(t, a, "outsider@example.test", true)
	creator := testSessionFor(t, a, creatorID)
	guest := testSessionFor(t, a, guestID)
	outsider := testSessionFor(t, a, outsiderID)

	created := callAPI(t, a, http.MethodPost, "/api/games", map[string]string{"name": "  Holiday exchange  "}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, created, http.StatusCreated)
	var gameResponse struct {
		Game struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"game"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &gameResponse); err != nil {
		t.Fatal(err)
	}
	gameID := gameResponse.Game.ID
	if !validUUID(gameID) || gameResponse.Game.Name != "Holiday exchange" || gameResponse.Game.State != "preparing" {
		t.Fatalf("unexpected created game: %+v", gameResponse.Game)
	}
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1 AND user_id=$2`, []any{gameID, creatorID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM wishlists WHERE game_id=$1 AND user_id=$2 AND confirmed=false`, []any{gameID, creatorID}, 1)
	invalidName := callAPI(t, a, http.MethodPost, "/api/games", map[string]string{"name": "  "}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, invalidName, http.StatusBadRequest)

	firstInvite := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/invites", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, firstInvite, http.StatusCreated)
	firstToken := inviteTokenFromResponse(t, firstInvite)
	secondInvite := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/invites", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, secondInvite, http.StatusCreated)
	secondToken := inviteTokenFromResponse(t, secondInvite)
	if firstToken == secondToken {
		t.Fatal("replacing invite reused the original secret token")
	}
	assertDBCount(t, a, `SELECT count(*) FROM game_invites WHERE game_id=$1 AND revoked_at IS NULL`, []any{gameID}, 1)
	oldInvite := callAPI(t, a, http.MethodGet, "/api/invites/"+firstToken, nil, nil, false, "")
	requireStatus(t, oldInvite, http.StatusNotFound)
	invite := callAPI(t, a, http.MethodGet, "/api/invites/"+secondToken, nil, nil, false, "")
	requireStatus(t, invite, http.StatusOK)
	if invite.Header().Get("Cache-Control") != "no-store" || invite.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("invite response is missing privacy headers: %v", invite.Header())
	}
	for _, privateField := range []string{"creator@example.test", "guest@example.test", "participants", "wishlist", "assignment"} {
		if strings.Contains(strings.ToLower(invite.Body.String()), privateField) {
			t.Errorf("public invite leaks private field %q: %s", privateField, invite.Body.String())
		}
	}
	accepted := callAPI(t, a, http.MethodPost, "/api/invites/"+secondToken+"/accept", map[string]string{}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, accepted, http.StatusOK)
	repeated := callAPI(t, a, http.MethodPost, "/api/invites/"+secondToken+"/accept", map[string]string{}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, repeated, http.StatusOK)
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1 AND user_id=$2`, []any{gameID, guestID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM wishlists WHERE game_id=$1 AND user_id=$2`, []any{gameID, guestID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1`, []any{gameID}, 2)
	memberDetails := callAPI(t, a, http.MethodGet, "/api/games/"+gameID, nil, &guest, false, "")
	requireStatus(t, memberDetails, http.StatusOK)
	if strings.Contains(memberDetails.Body.String(), "@example.test") || strings.Contains(memberDetails.Body.String(), "participants") || strings.Contains(memberDetails.Body.String(), "assignment") {
		t.Fatalf("member game response leaks private data: %s", memberDetails.Body.String())
	}
	outsiderDetails := callAPI(t, a, http.MethodGet, "/api/games/"+gameID, nil, &outsider, false, "")
	requireStatus(t, outsiderDetails, http.StatusNotFound)
	creatorParticipants := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/participants", nil, &creator, false, "")
	requireStatus(t, creatorParticipants, http.StatusOK)
	assertParticipantRosterWhitelist(t, creatorParticipants, creatorID, guestID)
	guestParticipants := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/participants", nil, &guest, false, "")
	requireStatus(t, guestParticipants, http.StatusOK)
	assertParticipantRosterWhitelist(t, guestParticipants, creatorID, guestID)
	outsiderParticipants := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/participants", nil, &outsider, false, "")
	requireStatus(t, outsiderParticipants, http.StatusNotFound)
	guestInvite := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/invites", map[string]string{}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, guestInvite, http.StatusForbidden)
	noCSRF := callAPI(t, a, http.MethodDelete, "/api/games/"+gameID+"/invites/active", nil, &creator, false, a.cfg.PublicOrigin)
	requireStatus(t, noCSRF, http.StatusForbidden)
	revoked := callAPI(t, a, http.MethodDelete, "/api/games/"+gameID+"/invites/active", nil, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, revoked, http.StatusNoContent)
	repeatedRevoke := callAPI(t, a, http.MethodDelete, "/api/games/"+gameID+"/invites/active", nil, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, repeatedRevoke, http.StatusNoContent)
	closedInvite := callAPI(t, a, http.MethodGet, "/api/invites/"+secondToken, nil, nil, false, "")
	requireStatus(t, closedInvite, http.StatusNotFound)
}

func assertParticipantRosterWhitelist(t *testing.T, response *httptest.ResponseRecorder, expectedIDs ...string) {
	t.Helper()
	var payload struct {
		Participants []map[string]json.RawMessage `json:"participants"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode participant list: %v", err)
	}
	if len(payload.Participants) != len(expectedIDs) {
		t.Fatalf("participant count = %d, want %d", len(payload.Participants), len(expectedIDs))
	}
	wantFields := map[string]bool{"id": true, "firstName": true, "lastName": true, "avatarUrl": true, "ready": true, "isMe": true}
	seenIDs := make(map[string]bool, len(payload.Participants))
	for _, participant := range payload.Participants {
		if len(participant) != len(wantFields) {
			t.Fatalf("participant has %d fields, want only the whitelist %v: %v", len(participant), wantFields, participant)
		}
		for name := range participant {
			if !wantFields[name] {
				t.Errorf("participant response includes non-whitelisted field %q", name)
			}
		}
		var id string
		if err := json.Unmarshal(participant["id"], &id); err != nil {
			t.Fatalf("decode participant id: %v", err)
		}
		seenIDs[id] = true
	}
	for _, id := range expectedIDs {
		if !seenIDs[id] {
			t.Errorf("participant list did not include expected member %q", id)
		}
	}
}

func TestAcceptInviteEnforcesTwoHundredMemberLimitAndAllowsExistingMember(t *testing.T) {
	a := newIntegrationApp(t)
	creatorID := seedTestUser(t, a, "limit-creator@example.test", true)
	extraID := seedTestUser(t, a, "limit-excluded@example.test", true)
	guestID := seedTestUser(t, a, "limit-guest@example.test", true)
	creator := testSessionFor(t, a, creatorID)
	guest := testSessionFor(t, a, guestID)
	gameID := newUUID()
	tx, err := a.db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `INSERT INTO games(id,creator_id,name) VALUES($1,$2,'Full game')`, gameID, creatorID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `INSERT INTO game_members(game_id,user_id) VALUES($1,$2)`, gameID, creatorID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `INSERT INTO users(id,email,first_name,last_name,gender,birth_date,avatar_kind,avatar_ref)
		SELECT gen_random_uuid(),'extra-' || n || '@example.test','Extra','Member','unspecified','1990-01-02','preset','male-01' FROM generate_series(1,198) AS n`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `INSERT INTO game_members(game_id,user_id) SELECT $1,id FROM users WHERE email LIKE 'extra-%@example.test'`, gameID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `INSERT INTO wishlists(game_id,user_id) SELECT $1,user_id FROM game_members WHERE game_id=$1`, gameID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1`, []any{gameID}, 199)
	inviteToken, err := randomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO game_invites(id,game_id,created_by,token_hash) VALUES($1,$2,$3,$4)`, newUUID(), gameID, creatorID, tokenHash(inviteToken)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO game_members(game_id,user_id) VALUES($1,$2)`, gameID, extraID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO wishlists(game_id,user_id) VALUES($1,$2)`, gameID, extraID); err != nil {
		t.Fatal(err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1`, []any{gameID}, 200)
	existing := callAPI(t, a, http.MethodPost, "/api/invites/"+inviteToken+"/accept", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, existing, http.StatusOK)
	limit := callAPI(t, a, http.MethodPost, "/api/invites/"+inviteToken+"/accept", map[string]string{}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, limit, http.StatusConflict)
	if responseErrorCode(t, limit) != "conflict" {
		t.Fatalf("unexpected member limit error: %s", limit.Body.String())
	}
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1`, []any{gameID}, 200)
}

func TestWishlistReadinessAndExclusionsAreCreatorScopedAndMutual(t *testing.T) {
	a := newIntegrationApp(t)
	creatorID := seedTestUser(t, a, "rules-creator@example.test", true)
	guestID := seedTestUser(t, a, "rules-guest@example.test", true)
	outsiderID := seedTestUser(t, a, "rules-outsider@example.test", true)
	creator := testSessionFor(t, a, creatorID)
	guest := testSessionFor(t, a, guestID)
	outsider := testSessionFor(t, a, outsiderID)
	gameID := seedTestGame(t, a, creatorID, []string{creatorID, guestID}, false)
	initial := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/wishlist/me", nil, &guest, false, "")
	requireStatus(t, initial, http.StatusOK)
	var wishlist map[string]any
	if err := json.Unmarshal(initial.Body.Bytes(), &wishlist); err != nil || wishlist["confirmed"] != false || wishlist["wants"] != "Book" {
		t.Fatalf("unexpected initial wishlist: %v err=%v", wishlist, err)
	}
	outsiderWishlist := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/wishlist/me", nil, &outsider, false, "")
	requireStatus(t, outsiderWishlist, http.StatusNotFound)
	unconfirmed := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/wishlist/me", map[string]any{"wants": "", "avoids": "", "confirmed": false}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, unconfirmed, http.StatusBadRequest)
	tooLong := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/wishlist/me", map[string]any{"wants": strings.Repeat("я", 5001), "avoids": "", "confirmed": true}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, tooLong, http.StatusBadRequest)
	emptyConfirmed := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/wishlist/me", map[string]any{"wants": "", "avoids": "", "confirmed": true}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, emptyConfirmed, http.StatusOK)
	assertDBCount(t, a, `SELECT count(*) FROM wishlists WHERE game_id=$1 AND user_id=$2 AND confirmed=true AND wants='' AND avoids=''`, []any{gameID, guestID}, 1)

	pairList := map[string]any{"pairs": []map[string]string{
		{"participantAId": guestID, "participantBId": creatorID},
		{"participantAId": creatorID, "participantBId": guestID},
	}}
	saved := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/exclusions", pairList, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, saved, http.StatusNoContent)
	assertDBCount(t, a, `SELECT count(*) FROM game_exclusions WHERE game_id=$1`, []any{gameID}, 1)
	var low, high string
	if err := a.db.QueryRow(context.Background(), `SELECT participant_low_id::text,participant_high_id::text FROM game_exclusions WHERE game_id=$1`, gameID).Scan(&low, &high); err != nil {
		t.Fatal(err)
	}
	if low >= high {
		t.Fatalf("exclusion pair was not canonicalized: %q %q", low, high)
	}
	creatorRead := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/exclusions", nil, &creator, false, "")
	requireStatus(t, creatorRead, http.StatusOK)
	guestRead := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/exclusions", nil, &guest, false, "")
	requireStatus(t, guestRead, http.StatusForbidden)
	invalid := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/exclusions", map[string]any{"pairs": []map[string]string{{"participantAId": creatorID, "participantBId": creatorID}}}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, invalid, http.StatusBadRequest)
	outsiderPair := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/exclusions", map[string]any{"pairs": []map[string]string{{"participantAId": creatorID, "participantBId": outsiderID}}}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, outsiderPair, http.StatusBadRequest)
	assertDBCount(t, a, `SELECT count(*) FROM game_exclusions WHERE game_id=$1`, []any{gameID}, 1)
}

func TestDrawRequiresReadinessAndAllowsExplicitlyEmptyWishlists(t *testing.T) {
	a := newIntegrationApp(t)
	creatorID := seedTestUser(t, a, "ready-creator@example.test", true)
	guestID := seedTestUser(t, a, "ready-guest@example.test", false)
	creator := testSessionFor(t, a, creatorID)
	guest := testSessionFor(t, a, guestID)
	gameID := seedTestGame(t, a, creatorID, []string{creatorID, guestID}, false)
	assertGameWishlistReadiness(t, callAPI(t, a, http.MethodGet, "/api/games/"+gameID, nil, &guest, false, ""), false, false)
	assignmentBeforeDraw := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/assignment/me", nil, &guest, false, "")
	requireStatus(t, assignmentBeforeDraw, http.StatusNotFound)
	firstDraw := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/draw", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, firstDraw, http.StatusConflict)
	if responseErrorCode(t, firstDraw) != "draw_not_ready" {
		t.Fatalf("unexpected readiness error: %s", firstDraw.Body.String())
	}
	emptyWishlist := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/wishlist/me", map[string]any{"wants": "", "avoids": "", "confirmed": true}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, emptyWishlist, http.StatusOK)
	assertGameWishlistReadiness(t, callAPI(t, a, http.MethodGet, "/api/games/"+gameID, nil, &guest, false, ""), false, true)
	readyProfile := callAPI(t, a, http.MethodPatch, "/api/profile", map[string]string{"firstName": "Guest", "lastName": "Ready", "gender": "unspecified", "birthDate": "2000-01-01"}, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, readyProfile, http.StatusOK)
	assertGameWishlistReadiness(t, callAPI(t, a, http.MethodGet, "/api/games/"+gameID, nil, &guest, false, ""), true, true)
	secondDraw := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/draw", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, secondDraw, http.StatusConflict)
	creatorWishlist := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/wishlist/me", map[string]any{"wants": "", "avoids": "", "confirmed": true}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, creatorWishlist, http.StatusOK)
	thirdDraw := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/draw", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, thirdDraw, http.StatusOK)
	assertDBCount(t, a, `SELECT count(*) FROM assignments WHERE game_id=$1`, []any{gameID}, 2)
	assignmentAfterDraw := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/assignment/me", nil, &guest, false, "")
	requireStatus(t, assignmentAfterDraw, http.StatusOK)
}

func assertGameWishlistReadiness(t *testing.T, response *httptest.ResponseRecorder, ready, wishlistConfirmed bool) {
	t.Helper()
	requireStatus(t, response, http.StatusOK)
	var payload struct {
		MyReady             bool `json:"myReady"`
		MyWishlistConfirmed bool `json:"myWishlistConfirmed"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode game readiness: %v", err)
	}
	if payload.MyReady != ready || payload.MyWishlistConfirmed != wishlistConfirmed {
		t.Fatalf("game readiness = (%t,%t), want (%t,%t); body: %s", payload.MyReady, payload.MyWishlistConfirmed, ready, wishlistConfirmed, response.Body.String())
	}
}

func TestDrawIsAtomicPrivateIdempotentAndHonorsMutualExclusions(t *testing.T) {
	a := newIntegrationApp(t)
	ids := []string{
		seedTestUser(t, a, "draw-a@example.test", true),
		seedTestUser(t, a, "draw-b@example.test", true),
		seedTestUser(t, a, "draw-c@example.test", true),
		seedTestUser(t, a, "draw-d@example.test", true),
	}
	creator := testSessionFor(t, a, ids[0])
	sessions := []*testSession{&creator, testPtrSession(testSessionFor(t, a, ids[1])), testPtrSession(testSessionFor(t, a, ids[2])), testPtrSession(testSessionFor(t, a, ids[3]))}
	gameID := seedTestGame(t, a, ids[0], ids, true)
	issuedInvite := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/invites", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, issuedInvite, http.StatusCreated)
	inviteToken := inviteTokenFromResponse(t, issuedInvite)
	pairs := map[string]any{"pairs": []map[string]string{{"participantAId": ids[0], "participantBId": ids[1]}}}
	if response := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/exclusions", pairs, &creator, true, a.cfg.PublicOrigin); response.Code != http.StatusNoContent {
		t.Fatalf("set exclusions returned %d: %s", response.Code, response.Body.String())
	}
	response := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/draw", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, response, http.StatusOK)
	assertDBCount(t, a, `SELECT count(*) FROM assignments WHERE game_id=$1`, []any{gameID}, len(ids))
	assertDBCount(t, a, `SELECT count(*) FROM games WHERE id=$1 AND state='drawn' AND drawn_at IS NOT NULL`, []any{gameID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM game_invites WHERE game_id=$1 AND revoked_at IS NULL`, []any{gameID}, 0)
	closedInvite := callAPI(t, a, http.MethodGet, "/api/invites/"+inviteToken, nil, nil, false, "")
	requireStatus(t, closedInvite, http.StatusNotFound)
	var pairsBefore map[string]string = make(map[string]string)
	rows, err := a.db.Query(context.Background(), `SELECT giver_id::text,recipient_id::text FROM assignments WHERE game_id=$1`, gameID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var giver, recipient string
		if err := rows.Scan(&giver, &recipient); err != nil {
			t.Fatal(err)
		}
		pairsBefore[giver] = recipient
	}
	rows.Close()
	if len(pairsBefore) != len(ids) {
		t.Fatalf("stored assignments = %d, want %d", len(pairsBefore), len(ids))
	}
	if pairsBefore[ids[0]] == ids[1] || pairsBefore[ids[1]] == ids[0] {
		t.Fatalf("mutually excluded pair was assigned: %v", pairsBefore)
	}
	seen := map[string]bool{}
	for giver, recipient := range pairsBefore {
		if giver == recipient || seen[recipient] {
			t.Fatalf("assignments are not a no-self one-to-one mapping: %v", pairsBefore)
		}
		seen[recipient] = true
	}
	for index, session := range sessions {
		assignment := callAPI(t, a, http.MethodGet, "/api/games/"+gameID+"/assignment/me", nil, session, false, "")
		requireStatus(t, assignment, http.StatusOK)
		var result struct {
			Recipient map[string]any `json:"recipient"`
			Wishlist  map[string]any `json:"wishlist"`
		}
		if err := json.Unmarshal(assignment.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Recipient["id"] != pairsBefore[ids[index]] || result.Wishlist["wants"] != "Book" || result.Wishlist["avoids"] != "Mug" {
			t.Fatalf("participant %s received incorrect private result: %s", ids[index], assignment.Body.String())
		}
		if len(result.Recipient) != 4 || len(result.Wishlist) != 2 || strings.Contains(assignment.Body.String(), "@example.test") || strings.Contains(assignment.Body.String(), "birthDate") || strings.Contains(assignment.Body.String(), "assignments") {
			t.Fatalf("assignment response contains unrelated private data: %s", assignment.Body.String())
		}
	}
	if repeat := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/draw", map[string]string{}, &creator, true, a.cfg.PublicOrigin); repeat.Code != http.StatusOK {
		t.Fatalf("repeat draw status = %d: %s", repeat.Code, repeat.Body.String())
	}
	assertDBCount(t, a, `SELECT count(*) FROM assignments WHERE game_id=$1`, []any{gameID}, len(ids))
	for _, blocked := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPut, "/api/games/" + gameID + "/wishlist/me", map[string]any{"wants": "later", "avoids": "", "confirmed": true}},
		{http.MethodPut, "/api/games/" + gameID + "/exclusions", map[string]any{"pairs": []any{}}},
		{http.MethodPost, "/api/games/" + gameID + "/invites", map[string]string{}},
	} {
		blockedResponse := callAPI(t, a, blocked.method, blocked.path, blocked.body, &creator, true, a.cfg.PublicOrigin)
		requireStatus(t, blockedResponse, http.StatusConflict)
	}
}

func TestImpossibleDrawLeavesNoAssignments(t *testing.T) {
	a := newIntegrationApp(t)
	ids := []string{seedTestUser(t, a, "impossible-a@example.test", true), seedTestUser(t, a, "impossible-b@example.test", true), seedTestUser(t, a, "impossible-c@example.test", true)}
	creator := testSessionFor(t, a, ids[0])
	gameID := seedTestGame(t, a, ids[0], ids, true)
	pairs := make([]map[string]string, 0, 3)
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			pairs = append(pairs, map[string]string{"participantAId": ids[i], "participantBId": ids[j]})
		}
	}
	exclusions := callAPI(t, a, http.MethodPut, "/api/games/"+gameID+"/exclusions", map[string]any{"pairs": pairs}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, exclusions, http.StatusNoContent)
	draw := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/draw", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, draw, http.StatusConflict)
	if responseErrorCode(t, draw) != "draw_impossible" {
		t.Fatalf("unexpected impossible draw response: %s", draw.Body.String())
	}
	assertDBCount(t, a, `SELECT count(*) FROM assignments WHERE game_id=$1`, []any{gameID}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM games WHERE id=$1 AND state='preparing' AND drawn_at IS NULL`, []any{gameID}, 1)
}

func TestParticipantsCanLeaveAndCreatorCanKickBeforeDraw(t *testing.T) {
	a := newIntegrationApp(t)
	ids := []string{seedTestUser(t, a, "leave-creator@example.test", true), seedTestUser(t, a, "leave-guest@example.test", true), seedTestUser(t, a, "leave-outsider@example.test", true)}
	creator, guest, outsider := testSessionFor(t, a, ids[0]), testSessionFor(t, a, ids[1]), testSessionFor(t, a, ids[2])
	gameID := seedTestGame(t, a, ids[0], ids[:2], true)
	if _, err := a.db.Exec(context.Background(), `INSERT INTO game_exclusions(game_id,participant_low_id,participant_high_id) VALUES($1,LEAST($2::uuid,$3::uuid),GREATEST($2::uuid,$3::uuid))`, gameID, ids[0], ids[1]); err != nil {
		t.Fatal(err)
	}

	selfKick := callAPI(t, a, http.MethodDelete, "/api/games/"+gameID+"/participants/me", nil, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, selfKick, http.StatusForbidden)
	guestKick := callAPI(t, a, http.MethodDelete, "/api/games/"+gameID+"/participants/"+ids[0], nil, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, guestKick, http.StatusForbidden)
	outsiderKick := callAPI(t, a, http.MethodDelete, "/api/games/"+gameID+"/participants/"+ids[1], nil, &outsider, true, a.cfg.PublicOrigin)
	requireStatus(t, outsiderKick, http.StatusForbidden)

	kick := callAPI(t, a, http.MethodDelete, "/api/games/"+gameID+"/participants/"+ids[1], nil, &creator, true, a.cfg.PublicOrigin)
	requireStatus(t, kick, http.StatusNoContent)
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1 AND user_id=$2`, []any{gameID, ids[1]}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM wishlists WHERE game_id=$1 AND user_id=$2`, []any{gameID, ids[1]}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM game_exclusions WHERE game_id=$1 AND (participant_low_id=$2 OR participant_high_id=$2)`, []any{gameID, ids[1]}, 0)

	leaveGame := seedTestGame(t, a, ids[0], ids[:2], true)
	leave := callAPI(t, a, http.MethodDelete, "/api/games/"+leaveGame+"/participants/me", nil, &guest, true, a.cfg.PublicOrigin)
	requireStatus(t, leave, http.StatusNoContent)
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1 AND user_id=$2`, []any{leaveGame, ids[1]}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM wishlists WHERE game_id=$1 AND user_id=$2`, []any{leaveGame, ids[1]}, 0)
}

func TestDrawCryptoFailureRollsBackWithoutLeakingDetails(t *testing.T) {
	a := newIntegrationApp(t)
	ids := []string{seedTestUser(t, a, "random-a@example.test", true), seedTestUser(t, a, "random-b@example.test", true)}
	creator := testSessionFor(t, a, ids[0])
	gameID := seedTestGame(t, a, ids[0], ids, true)
	oldReader := rand.Reader
	rand.Reader = failedRandomReader{}
	response := callAPI(t, a, http.MethodPost, "/api/games/"+gameID+"/draw", map[string]string{}, &creator, true, a.cfg.PublicOrigin)
	rand.Reader = oldReader
	requireStatus(t, response, http.StatusInternalServerError)
	if strings.Contains(response.Body.String(), "random") || strings.Contains(response.Body.String(), "crypto") {
		t.Fatalf("draw response leaked random source error: %s", response.Body.String())
	}
	assertDBCount(t, a, `SELECT count(*) FROM assignments WHERE game_id=$1`, []any{gameID}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM games WHERE id=$1 AND state='preparing'`, []any{gameID}, 1)
}

func inviteTokenFromResponse(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(payload.URL, "/")
	if len(parts) == 0 || len(parts[len(parts)-1]) != 43 {
		t.Fatalf("invite URL did not contain a 32-byte opaque token: %q", payload.URL)
	}
	return parts[len(parts)-1]
}

func testPtrSession(value testSession) *testSession { return &value }
