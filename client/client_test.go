package client

import (
	"bpl/apperr"
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ========== PriorityMutex ==========

func TestPriorityMutex_LockUnlock(t *testing.T) {
	m := NewPriorityMutex()
	m.Lock()
	m.Unlock()
}

func TestPriorityMutex_PriorityLockUnlock(t *testing.T) {
	m := NewPriorityMutex()
	m.PriorityLock()
	m.PriorityUnlock()
}

func TestPriorityMutex_PrioritySkipsQueue(t *testing.T) {
	m := NewPriorityMutex()

	var order []string
	var orderMu sync.Mutex
	record := func(name string) {
		orderMu.Lock()
		order = append(order, name)
		orderMu.Unlock()
	}

	var wg sync.WaitGroup

	// Hold the mutex via Lock(). This holds both lowPriorityAccess and
	// dataMutex (nextToAccess is released during Lock).
	m.Lock()

	// LP1 and LP2 both block on lowPriorityAccess (held by us).
	wg.Go(func() {
		m.Lock()
		record("LP1")
		m.Unlock()
	})
	time.Sleep(20 * time.Millisecond)

	wg.Go(func() {
		m.Lock()
		record("LP2")
		m.Unlock()
	})
	time.Sleep(20 * time.Millisecond)

	// PRIO skips lowPriorityAccess entirely — it only needs nextToAccess
	// (free) then dataMutex (held by us). So it waits directly on dataMutex,
	// ahead of LP1/LP2 who are still stuck on lowPriorityAccess.
	wg.Go(func() {
		m.PriorityLock()
		record("PRIO")
		m.PriorityUnlock()
	})
	time.Sleep(20 * time.Millisecond)

	// Release: dataMutex.Unlock lets PRIO in immediately.
	// lowPriorityAccess.Unlock lets LP1 start its Lock chain.
	// PRIO finishes first despite starting last.
	m.Unlock()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for goroutines")
	}

	assert.Equal(t, []string{"PRIO", "LP1", "LP2"}, order)
}

// ========== Policy ==========

func TestPolicy_CurrentHits(t *testing.T) {
	p := Policy{MaxHits: 5, Period: 10 * time.Second}

	now := time.Now()
	times := []time.Time{
		now.Add(-20 * time.Second), // outside period
		now.Add(-5 * time.Second),  // inside
		now.Add(-2 * time.Second),  // inside
		now.Add(-1 * time.Second),  // inside
	}
	assert.Equal(t, 3, p.CurrentHits(times))
}

func TestPolicy_CurrentHits_Empty(t *testing.T) {
	p := Policy{MaxHits: 5, Period: 10 * time.Second}
	assert.Equal(t, 0, p.CurrentHits(nil))
}

func TestPolicy_IsViolated_True(t *testing.T) {
	p := Policy{MaxHits: 2, Period: 10 * time.Second}
	now := time.Now()
	times := []time.Time{now.Add(-1 * time.Second), now.Add(-2 * time.Second)}
	assert.True(t, p.IsViolated(times))
}

func TestPolicy_IsViolated_False(t *testing.T) {
	p := Policy{MaxHits: 5, Period: 10 * time.Second}
	now := time.Now()
	times := []time.Time{now.Add(-1 * time.Second)}
	assert.False(t, p.IsViolated(times))
}

// ========== AsyncHttpClient helpers ==========

func newTestClient() *AsyncHttpClient {
	u, _ := url.Parse("http://example.com")
	return NewAsyncHttpClient(u, "test-agent", 10.0)
}

func TestGetRules(t *testing.T) {
	c := newTestClient()
	headers := http.Header{}
	headers.Set("X-Rate-Limit-Rules", "rule1,rule2,rule3")
	assert.Equal(t, []string{"rule1", "rule2", "rule3"}, c.getRules(headers))
}

func TestGetRules_Empty(t *testing.T) {
	c := newTestClient()
	headers := http.Header{}
	assert.Nil(t, c.getRules(headers))
}

func TestParsePolicies(t *testing.T) {
	c := newTestClient()
	headers := http.Header{}
	headers.Set("X-Rate-Limit-MyRule", "30:60:120,100:120:900")
	headers.Set("X-Rate-Limit-MyRule-State", "5:60:0,20:120:0")
	result := c.parsePolicies("MyRule", headers)
	require.Len(t, result, 2)
	for policy, currentHits := range result {
		if policy.MaxHits == 30 {
			assert.Equal(t, 5, currentHits)
		} else if policy.MaxHits == 100 {
			assert.Equal(t, 20, currentHits)
		}
	}
}

func TestParsePolicies_EmptyHeaders(t *testing.T) {
	c := newTestClient()
	result := c.parsePolicies("Missing", http.Header{})
	assert.Nil(t, result)
}

func TestCanMakeRequest_FirstRequest(t *testing.T) {
	c := newTestClient()
	key := RequestKey{Token: "tok", Endpoint: "ep"}
	// First request always allowed (creates dummy policy)
	assert.True(t, c.canMakeRequest(key))
}

func TestCanMakeRequest_PolicyViolated(t *testing.T) {
	c := newTestClient()
	key := RequestKey{Token: "tok", Endpoint: "ep"}
	c.rateLimitPolicies[key] = map[string][]Policy{
		"rule": {{MaxHits: 1, Period: 10 * time.Second}},
	}
	now := time.Now()
	c.requestTimestamps[key] = []time.Time{now}
	assert.False(t, c.canMakeRequest(key))
}

func TestIpIsRateLimited_NoRequests(t *testing.T) {
	c := newTestClient()
	assert.False(t, c.ipIsRateLimited())
}

func TestIpIsRateLimited_RecentRequest(t *testing.T) {
	c := newTestClient()
	key := RequestKey{Token: "tok", Endpoint: "ep"}
	c.requestTimestamps[key] = []time.Time{time.Now()}
	assert.True(t, c.ipIsRateLimited())
}

// ========== PoB share links ==========

func TestParsePoBShareLink(t *testing.T) {
	tests := []struct {
		url         string
		site        PoBShareSite
		downloadURL string
	}{
		{"https://maxroll.gg/poe/pob/abc123", PoBShareSiteMaxroll, "https://maxroll.gg/poe/api/pob/abc123"},
		{"https://pob.codes/b/abc123?x=1", PoBShareSitePoBCodes, "https://api.pob.codes/abc123/raw"},
		{"https://pobb.in/abc-123", PoBShareSitePobbIn, "https://pobb.in/pob/abc-123"},
		{"  https://www.pobb.in/abc  ", PoBShareSitePobbIn, "https://pobb.in/pob/abc"},
		{"https://poe.ninja/pob/abc", PoBShareSitePoeNinja, "https://poe.ninja/poe1/pob/raw/abc"},
		{"https://poe.ninja/poe1/pob/abc", PoBShareSitePoeNinja, "https://poe.ninja/poe1/pob/raw/abc"},
		{"https://poe.ninja/poe2/pob/abc", PoBShareSitePoeNinja, "https://poe.ninja/poe2/pob/raw/abc"},
		{"http://pastebin.com/abc", PoBShareSitePastebin, "https://pastebin.com/raw/abc"},
		{"https://pastebinp.com/abc", PoBShareSitePastebinP, "https://pastebinp.com/raw/abc"},
		{"https://rentry.co/abc", PoBShareSiteRentry, "https://rentry.co/paste/abc/raw"},
		{"https://poedb.tw/pob/abc", PoBShareSitePoeDB, "https://poedb.tw/pob/abc/raw"},
		// the ID is escaped, so it can't change the path or query of the download URL
		{"https://pobb.in/a%3Fb%23c", PoBShareSitePobbIn, "https://pobb.in/pob/a%3Fb%23c"},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			link, err := ParsePoBShareLink(tc.url)
			require.NoError(t, err)
			assert.Equal(t, tc.site, link.Site)
			downloadURL, err := link.downloadURL()
			require.NoError(t, err)
			assert.Equal(t, tc.downloadURL, downloadURL)
		})
	}
}

func TestParsePoBShareLink_NinjaCharacter(t *testing.T) {
	link, err := ParsePoBShareLink("https://poe.ninja/de/poe2/builds/conquerorsofwraeclast/character/Someone-1234/Some%20Char?timemachine=day-3&type=exp")

	require.NoError(t, err)
	assert.Equal(t, PoBShareSitePoeNinjaCharacter, link.Site)
	assert.Equal(t, &NinjaLink{
		GameVersion: PoE2,
		Character:   &NinjaCharacter{League: "conquerorsofwraeclast", Account: "Someone-1234", Name: "Some Char", TimeMachine: "day-3"},
	}, link.Ninja)
}

func TestParsePoBShareLink_Unrecognized(t *testing.T) {
	for _, u := range []string{
		"",
		"not a url",
		"ftp://pobb.in/abc",
		"https://example.com/abc",
		"https://pobb.in/",
		"https://maxroll.gg/poe/build-guides/abc",
		"https://poe.ninja/poe1/builds/covens",
		"https://poe.ninja/poe1/economy/covens/currency",
	} {
		_, err := ParsePoBShareLink(u)
		assert.ErrorIs(t, err, apperr.ErrInvalid, u)
	}
}

// pobCode is a minimal valid PoB export in PoB's own alphabet (- and _).
func pobCode(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	_, err := w.Write([]byte(`<?xml version="1.0"?><PathOfBuilding><Build level="95" className="Witch" ascendClassName="Occultist"/></PathOfBuilding>`))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return base64.URLEncoding.EncodeToString(buf.Bytes())
}

type ninjaRequest struct {
	path  string
	query url.Values
}

func newFakeNinja(t *testing.T, pobResponse string) *[]ninjaRequest {
	t.Helper()
	var seen []ninjaRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/poe1/api/data/snapshot-versions":
			if r.URL.Query().Get("league") != "pl86992" {
				w.Write([]byte(`[]`))
				return
			}
			w.Write([]byte(`[
				{"url":"pl86992","type":"exp","name":"SGF Vespers Treasure (PL86992)","version":"8f54","snapshotName":"sgf-vespers-treasure-(pl86992)","overviewType":0},
				{"url":"pl86992","type":"depthsolo","name":"SGF Vespers Treasure (PL86992)","version":"3137","snapshotName":"sgf-vespers-treasure-(pl86992)","overviewType":1}
			]`))
		case "/poe2/api/data/snapshot-versions":
			w.Write([]byte(`[{"url":"conquerorsofwraeclast","name":"Conquerors of Wraeclast","version":"3dd1","snapshotName":"conquerors-of-wraeclast","overviewType":0}]`))
		case "/poe1/pob/raw/overview/code", "/poe2/pob/raw/overview/code", "/poe1/pob/raw/abc":
			seen = append(seen, ninjaRequest{r.URL.Path, r.URL.Query()})
			w.Write([]byte(pobResponse))
		case "/poe1/pob/raw/broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	previous := ninjaBaseURL
	ninjaBaseURL = server.URL
	t.Cleanup(func() { ninjaBaseURL = previous })
	return &seen
}

func TestFetchPoBFromShareLink_NinjaCharacterPage(t *testing.T) {
	code := pobCode(t)
	requests := newFakeNinja(t, code+"\n")

	result, err := FetchPoBFromShareLink("https://poe.ninja/poe1/builds/pl86992/character/Keltra-6990/Kel_Sleeping?i=0&search=sort%3Ddps&timemachine=day-3")

	require.NoError(t, err)
	assert.Equal(t, code, result)
	require.Len(t, *requests, 1)
	assert.Equal(t, "/poe1/pob/raw/overview/code", (*requests)[0].path)
	query := (*requests)[0].query
	assert.Equal(t, "Keltra-6990", query.Get("account"))
	assert.Equal(t, "Kel_Sleeping", query.Get("name"))
	assert.Equal(t, "sgf-vespers-treasure-(pl86992)", query.Get("overview"))
	assert.Equal(t, "exp", query.Get("type"))
	assert.Equal(t, "day-3", query.Get("timeMachine"))
}

func TestFetchPoBFromShareLink_NinjaCharacterPage_NoGameNoTimeMachine(t *testing.T) {
	requests := newFakeNinja(t, pobCode(t))

	_, err := FetchPoBFromShareLink("https://poe.ninja/builds/pl86992/character/Keltra-6990/Kel%20Sleeping?type=depthsolo")

	require.NoError(t, err)
	require.Len(t, *requests, 1)
	query := (*requests)[0].query
	assert.False(t, query.Has("timeMachine"))
	assert.Equal(t, "Kel Sleeping", query.Get("name"))
	assert.Equal(t, "depthsolo", query.Get("type"))
}

func TestFetchPoBFromShareLink_NinjaCharacterPage_Poe2(t *testing.T) {
	requests := newFakeNinja(t, pobCode(t))

	_, err := FetchPoBFromShareLink("https://poe.ninja/de/poe2/builds/conquerorsofwraeclast/character/Someone-1234/Some_Char")

	require.NoError(t, err)
	require.Len(t, *requests, 1)
	assert.Equal(t, "/poe2/pob/raw/overview/code", (*requests)[0].path)
	query := (*requests)[0].query
	assert.Equal(t, "conquerors-of-wraeclast", query.Get("overview"))
	assert.False(t, query.Has("type"))
}

func TestFetchPoBFromShareLink_WrappedCode(t *testing.T) {
	code := pobCode(t)
	newFakeNinja(t, code[:10]+"\r\n"+code[10:])

	result, err := FetchPoBFromShareLink("https://poe.ninja/pob/abc")

	require.NoError(t, err)
	assert.Equal(t, code, result)
}

func TestFetchPoBFromShareLink_Errors(t *testing.T) {
	newFakeNinja(t, "<html>not a build</html>")

	tests := []struct {
		url    string
		status int
	}{
		{"https://example.com/abc", http.StatusBadRequest},
		{"https://poe.ninja/pob/abc", http.StatusBadRequest}, // not a PoB code
		{"https://poe.ninja/pob/missing", http.StatusNotFound},
		{"https://poe.ninja/poe1/builds/nosuchleague/character/Keltra-6990/Kel_Sleeping", http.StatusNotFound},
		{"https://poe.ninja/pob/broken", http.StatusBadGateway},
	}
	for _, tc := range tests {
		_, err := FetchPoBFromShareLink(tc.url)
		require.Error(t, err, tc.url)
		assert.Equal(t, tc.status, apperr.Status(err), "%s: %v", tc.url, err)
		assert.NotContains(t, err.Error(), "not a build", tc.url)
		assert.NotContains(t, err.Error(), "http", "%s: the error must not show the URLs we request", tc.url)
	}
}
