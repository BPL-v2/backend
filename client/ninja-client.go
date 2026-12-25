package client

import (
	"bpl/apperr"
	"bpl/utils"
	"fmt"
	"net/url"
	"regexp"
)

var ninjaBaseURL = "https://poe.ninja"

// NinjaLink is the poe.ninja specific part of a PoBShareLink.
type NinjaLink struct {
	// poe.ninja serves both games under their own paths.
	GameVersion GameVersion
	// Character is set for character pages (PoBShareSitePoeNinjaCharacter) only.
	Character *NinjaCharacter
}

// NinjaCharacter is a character on a poe.ninja builds page:
// https://poe.ninja/<game>/builds/<league>/character/<account>/<name>?type=exp&timemachine=day-3
type NinjaCharacter struct {
	League      string // league slug from the URL, e.g. "covens" or "pl86992"
	Account     string
	Name        string
	Type        string // poe1 only: snapshot type, e.g. "exp" or "depthsolo"
	TimeMachine string // e.g. "day-3", empty for the current snapshot
}

type NinjaSnapshotVersion struct {
	URL          string `json:"url"`
	Type         string `json:"type"` // not set for poe2
	Name         string `json:"name"`
	Version      string `json:"version"`
	SnapshotName string `json:"snapshotName"`
}

// poe.ninja pages can start with a locale: /de/poe1/..., /pt-br/poe2/...
var ninjaLocale = regexp.MustCompile(`^[a-z]{2}(-[a-z]{2})?$`)

// parseNinjaLink recognises poe.ninja share links (/pob/<id>) and character
// pages from the path segments of a poe.ninja URL. Links without a game are poe1.
func parseNinjaLink(segments []string, query url.Values) (*PoBShareLink, bool) {
	if len(segments) > 0 && ninjaLocale.MatchString(segments[0]) {
		segments = segments[1:]
	}
	game := PoE1
	if len(segments) > 0 && (segments[0] == string(PoE1) || segments[0] == string(PoE2)) {
		game = GameVersion(segments[0])
		segments = segments[1:]
	}
	if captures, ok := matchPath(segments, "pob", "*"); ok {
		return &PoBShareLink{Site: PoBShareSitePoeNinja, ID: captures[0], Ninja: &NinjaLink{GameVersion: game}}, true
	}
	captures, ok := matchPath(segments, "builds", "*", "character", "*", "*")
	if !ok {
		return nil, false
	}
	character := &NinjaCharacter{
		League:      captures[0],
		Account:     captures[1],
		Name:        captures[2],
		TimeMachine: query.Get("timemachine"),
	}
	if game == PoE1 {
		character.Type = query.Get("type")
		if character.Type == "" {
			character.Type = "exp"
		}
	}
	return &PoBShareLink{Site: PoBShareSitePoeNinjaCharacter, Ninja: &NinjaLink{GameVersion: game, Character: character}}, true
}

func GetNinjaSnapshotVersions(game GameVersion, league string) ([]*NinjaSnapshotVersion, error) {
	return fetchJSON[[]*NinjaSnapshotVersion](fmt.Sprintf("%s/%s/api/data/snapshot-versions?league=%s", ninjaBaseURL, game, url.QueryEscape(league)))
}

// ninjaCharacterPoBURL returns where to download a character's PoB export: the
// endpoint poe.ninja's "Open in Path of Building" link
// (pob://poeninja/overview/code) points Path of Building to.
func ninjaCharacterPoBURL(link *NinjaLink) (string, error) {
	character := link.Character
	snapshots, err := GetNinjaSnapshotVersions(link.GameVersion, character.League)
	if err != nil {
		return "", err
	}
	snapshot, found := utils.FindFirst(snapshots, func(s *NinjaSnapshotVersion) bool {
		return s.URL == character.League && s.Type == character.Type
	})
	if !found {
		return "", apperr.New(apperr.ErrNotFound, fmt.Sprintf("PoE Ninja has no builds for league %q", character.League))
	}
	query := url.Values{
		"account":  {character.Account},
		"name":     {character.Name},
		"overview": {snapshot.SnapshotName},
	}
	if character.Type != "" {
		query.Set("type", character.Type)
	}
	if character.TimeMachine != "" {
		query.Set("timeMachine", character.TimeMachine)
	}
	return fmt.Sprintf("%s/%s/pob/raw/overview/code?%s", ninjaBaseURL, link.GameVersion, query.Encode()), nil
}
