package client

import (
	"bpl/apperr"
	"bpl/utils"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

// PoBShareSite is a site a Path of Building export can be shared on. The
// share links mirror buildSites.websiteList in PathOfBuildingCommunity/
// PathOfBuilding's src/Modules/BuildSiteTools.lua, so we accept the same links
// a user would paste into the desktop app, plus poe.ninja character pages.
type PoBShareSite int

const (
	PoBShareSiteMaxroll PoBShareSite = iota
	PoBShareSitePoBCodes
	PoBShareSitePobbIn
	PoBShareSitePoeNinja
	PoBShareSitePoeNinjaCharacter
	PoBShareSitePastebin
	PoBShareSitePastebinP
	PoBShareSiteRentry
	PoBShareSitePoeDB
)

// PoBShareLink is a parsed share link.
type PoBShareLink struct {
	Site PoBShareSite
	// ID is the share ID, for every site but PoBShareSitePoeNinjaCharacter.
	ID string
	// Ninja is set for PoBShareSitePoeNinja and PoBShareSitePoeNinjaCharacter.
	Ninja *NinjaLink
}

// The longest PoB exports are a few hundred KB.
const maxPoBShareResponseSize = 4 << 20

// Messages for the user: the URLs we request are logged, not shown.
var (
	errUnrecognizedShareLink = apperr.New(apperr.ErrInvalid, "unrecognized PoB share link")
	errNoBuildFound          = apperr.New(apperr.ErrNotFound, "no build could be found for this link")
	errNoPoBExport           = apperr.New(apperr.ErrInvalid, "this link does not contain a Path of Building export")
	errShareSiteFailed       = apperr.New(apperr.ErrUpstream, "the build could not be loaded from this link, try again later")
)

// ParsePoBShareLink recognises a share link of one of the PoBShareSites.
func ParsePoBShareLink(rawURL string) (*PoBShareLink, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errUnrecognizedShareLink
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	shareID := func(site PoBShareSite, pattern ...string) (*PoBShareLink, bool) {
		captures, ok := matchPath(segments, pattern...)
		if !ok {
			return nil, false
		}
		return &PoBShareLink{Site: site, ID: captures[0]}, true
	}

	var link *PoBShareLink
	var ok bool
	switch strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") {
	case "maxroll.gg":
		link, ok = shareID(PoBShareSiteMaxroll, "poe", "pob", "*")
	case "pob.codes":
		link, ok = shareID(PoBShareSitePoBCodes, "b", "*")
	case "pobb.in":
		link, ok = shareID(PoBShareSitePobbIn, "*")
	case "pastebin.com":
		link, ok = shareID(PoBShareSitePastebin, "*")
	case "pastebinp.com":
		link, ok = shareID(PoBShareSitePastebinP, "*")
	case "rentry.co":
		link, ok = shareID(PoBShareSiteRentry, "*")
	case "poedb.tw":
		link, ok = shareID(PoBShareSitePoeDB, "pob", "*")
	case "poe.ninja":
		link, ok = parseNinjaLink(segments, u.Query())
	}
	if !ok {
		return nil, errUnrecognizedShareLink
	}
	return link, nil
}

// FetchPoBFromShareLink resolves a share link (see ParsePoBShareLink) into its
// raw PoB export code.
func FetchPoBFromShareLink(rawURL string) (string, error) {
	link, err := ParsePoBShareLink(rawURL)
	if err != nil {
		return "", err
	}
	return link.FetchPoB()
}

// FetchPoB downloads the PoB export code the link points to.
func (l *PoBShareLink) FetchPoB() (string, error) {
	downloadURL, err := l.downloadURL()
	if err != nil {
		return "", err
	}
	body, err := fetchBody(downloadURL)
	if err != nil {
		return "", err
	}
	// pastes may wrap the code over several lines
	code := strings.Join(strings.Fields(string(body)), "")
	// DecodePoBExport's errors contain the whole input, so don't pass them on
	if _, err := DecodePoBExport(code); err != nil {
		slog.Warn("PoB share link has no PoB export", "url", downloadURL)
		return "", errNoPoBExport
	}
	return code, nil
}

func (l *PoBShareLink) downloadURL() (string, error) {
	id := url.PathEscape(l.ID)
	switch l.Site {
	case PoBShareSiteMaxroll:
		return "https://maxroll.gg/poe/api/pob/" + id, nil
	case PoBShareSitePoBCodes:
		return "https://api.pob.codes/" + id + "/raw", nil
	case PoBShareSitePobbIn:
		return "https://pobb.in/pob/" + id, nil
	case PoBShareSitePoeNinja:
		return fmt.Sprintf("%s/%s/pob/raw/%s", ninjaBaseURL, l.Ninja.GameVersion, id), nil
	case PoBShareSitePoeNinjaCharacter:
		return ninjaCharacterPoBURL(l.Ninja)
	case PoBShareSitePastebin:
		return "https://pastebin.com/raw/" + id, nil
	case PoBShareSitePastebinP:
		return "https://pastebinp.com/raw/" + id, nil
	case PoBShareSiteRentry:
		return "https://rentry.co/paste/" + id + "/raw", nil
	case PoBShareSitePoeDB:
		return "https://poedb.tw/pob/" + id + "/raw", nil
	}
	return "", fmt.Errorf("no download URL for PoBShareSite %d", l.Site)
}

// matchPath reports whether the path segments have the shape of pattern, in
// which "*" stands for any one segment. It returns the segments matched by "*".
func matchPath(segments []string, pattern ...string) ([]string, bool) {
	if len(segments) != len(pattern) {
		return nil, false
	}
	var captures []string
	for i, part := range pattern {
		switch {
		case part == "*" && segments[i] != "":
			captures = append(captures, segments[i])
		case part != segments[i]:
			return nil, false
		}
	}
	return captures, true
}

// fetchBody GETs requestURL and returns the body of a 200 response.
func fetchBody(requestURL string) ([]byte, error) {
	request, err := http.NewRequest("GET", requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	request.Header.Set("User-Agent", "bpl-pob-import")
	response, err := httpClient.Do(request)
	if err != nil {
		slog.Warn("PoB share link request failed", "url", requestURL, "error", err)
		return nil, errShareSiteFailed
	}
	defer utils.Closer(response.Body)()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return nil, errNoBuildFound
	case response.StatusCode != http.StatusOK:
		slog.Warn("PoB share link request failed", "url", requestURL, "status", response.StatusCode)
		return nil, errShareSiteFailed
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxPoBShareResponseSize+1))
	if err != nil {
		slog.Warn("PoB share link response could not be read", "url", requestURL, "error", err)
		return nil, errShareSiteFailed
	}
	if len(body) > maxPoBShareResponseSize {
		slog.Warn("PoB share link response is too large", "url", requestURL)
		return nil, errShareSiteFailed
	}
	return body, nil
}

func fetchJSON[T any](requestURL string) (T, error) {
	var result T
	body, err := fetchBody(requestURL)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(body, &result); err != nil {
		slog.Warn("PoB share link response could not be decoded", "url", requestURL, "error", err)
		return result, errShareSiteFailed
	}
	return result, nil
}
