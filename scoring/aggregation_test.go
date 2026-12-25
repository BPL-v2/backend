package scoring

import (
	"bpl/repository"
	"bpl/testdb"
	"context"
	"fmt"
	"log"
	"os"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/stretchr/testify/assert"
)

var db *gorm.DB

func TestMain(m *testing.M) {
	var stop func()
	var err error
	db, stop, err = testdb.Start(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	err = db.AutoMigrate(
		&repository.Event{},
		&repository.Objective{},
		&repository.Condition{},
		&repository.Team{},
		&repository.User{},
		&repository.TeamUser{},
		&repository.StashChange{},
		&repository.ObjectiveMatch{},
		&repository.Submission{},
		&repository.ClientCredentials{},
		&repository.Signup{},
		&repository.Oauth{},
		&repository.KafkaConsumer{},
	)
	if err != nil {
		stop()
		log.Fatalf("AutoMigrate failed: %v", err)
	}
	code := m.Run()
	stop()
	os.Exit(code)
}

func TearDown() {
	db.Exec("DELETE FROM bpl2.objective_matches")
	db.Exec("DELETE FROM bpl2.objectives")
	db.Exec("DELETE FROM bpl2.conditions")
	db.Exec("DELETE FROM bpl2.scoring_categories")
	db.Exec("DELETE FROM bpl2.events")
	db.Exec("DELETE FROM bpl2.teams")
	db.Exec("DELETE FROM bpl2.users")
	db.Exec("DELETE FROM bpl2.team_users")
	db.Exec("DELETE FROM bpl2.stash_changes")
}

func SetUp() *repository.Event {
	event := &repository.Event{
		Name:                 "event1",
		MaxSize:              10,
		IsCurrent:            true,
		ApplicationStartTime: time.Now(),
		EventStartTime:       time.Now(),
		EventEndTime:         time.Now(),
		Teams: []*repository.Team{
			{
				Name: "team1",
				Users: []*repository.User{
					{
						DisplayName: "user1",
					},
					{
						DisplayName: "user2",
					},
				},
				AllowedClasses: []string{},
			},
			{
				Name: "team2",
				Users: []*repository.User{
					{
						DisplayName: "user3",
					},
					{
						DisplayName: "user4",
					},
				},
				AllowedClasses: []string{},
			},
		},
		Objectives: []*repository.Objective{
			{
				Name: "category1",
			},
		},
	}
	err := db.Create(event).Error
	if err != nil {
		log.Fatalf("Error creating event: %v", err)
	}
	return event
}

func TestAggregateMatchesEarliestFresh(t *testing.T) {
	// this tests that an objective that has the counting method FIRST_FRESH_COMPLETION will only be counted as finished if the item
	// stays with the team that found it until the end
	event := SetUp()
	defer TearDown()
	objective := &repository.Objective{
		Name:           "objective1",
		CountingMethod: repository.CountingMethodFirstFreshCompletion,
		RequiredAmount: 1,
		ParentId:       &event.Objectives[0].Id,
		ObjectiveType:  repository.ObjectiveTypeItem,
		TrackedValue:   repository.TrackedValueStackSize,
		SyncStatus:     repository.SyncStatusSynced,
		EventId:        event.Id,
	}
	err := db.Create(objective).Error
	if err != nil {
		t.Errorf("Error creating objective: %v", err)
	}
	now := time.Now()
	stashChanges := []*repository.StashChange{
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now,
		},
		{
			StashId:   "stash2",
			EventId:   event.Id,
			Timestamp: now,
		},
		// stashes are found again in another change later
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now.Add(time.Hour),
		},
		{
			StashId:   "stash2",
			EventId:   event.Id,
			Timestamp: now.Add(time.Hour),
		},
	}
	db.Create(stashChanges)

	objectiveMatches := []*repository.ObjectiveMatch{
		// objective match is found in the first stash in the first change
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now,
			Number:        1,
			UserId:        &event.Teams[0].Users[0].Id,
			TeamId:        event.Teams[0].Id,
			StashChangeId: &stashChanges[0].Id,
		},
		// objective match is found in the second stash in the first change
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now,
			Number:        1,
			UserId:        &event.Teams[1].Users[0].Id,
			TeamId:        event.Teams[1].Id,
			StashChangeId: &stashChanges[1].Id,
		},
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now.Add(time.Hour),
			Number:        1,
			UserId:        &event.Teams[1].Users[0].Id,
			TeamId:        event.Teams[1].Id,
			StashChangeId: &stashChanges[2].Id,
		},
	}
	db.Create(objectiveMatches)

	matches := AggregateMatches(db, event, []*repository.Objective{objective})
	fmt.Printf("Matches: %+v\n", matches[2][1])
	objMatches, ok := matches[objective.Id]
	assert.True(t, ok, "Objective should be found in matches")
	_, ok = objMatches[event.Teams[0].Id]
	assert.False(t, ok, "Team1 should not have a match since no match was found in the first stash change")
	team2Match, ok := objMatches[event.Teams[1].Id]
	assert.True(t, ok, "Team2 should have a match")
	assert.InDelta(t, now.Unix(), team2Match.Timestamp.Unix(), 1, "match should have the timestamp of the match when it was first found")
}

func TestAggregateMatchesEarliestFreshStashMixup(t *testing.T) {
	// this tests that trading an item to a player in the same team will not keep the finishing time and player of the match when it was first scored
	event := SetUp()
	// defer TearDown()
	objective := &repository.Objective{
		Name:           "objective1",
		CountingMethod: repository.CountingMethodFirstFreshCompletion,
		RequiredAmount: 1,
		ParentId:       &event.Objectives[0].Id,
		ObjectiveType:  repository.ObjectiveTypeItem,
		TrackedValue:   repository.TrackedValueStackSize,
		SyncStatus:     repository.SyncStatusSynced,
		EventId:        event.Id,
	}
	err := db.Create(objective).Error
	if err != nil {
		t.Errorf("Error creating objective: %v", err)
	}
	now := time.Now()
	stashChanges := []*repository.StashChange{
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now,
		},
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now.Add(time.Hour),
		},
		{
			StashId:   "stash2",
			EventId:   event.Id,
			Timestamp: now.Add(time.Hour),
		},
	}
	db.Create(stashChanges)

	objectiveMatches := []*repository.ObjectiveMatch{
		// objective match is found in stash of user1 of team 1
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now,
			Number:        1,
			UserId:        &event.Teams[0].Users[0].Id,
			TeamId:        event.Teams[0].Id,
			StashChangeId: &stashChanges[0].Id,
		},
		// objective match is found later only in stash of user2 of team 1
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now.Add(time.Hour),
			Number:        1,
			UserId:        &event.Teams[0].Users[1].Id,
			TeamId:        event.Teams[0].Id,
			StashChangeId: &stashChanges[2].Id,
		},
	}
	db.Create(objectiveMatches)

	matches := AggregateMatches(db, event, []*repository.Objective{objective})
	objMatches, ok := matches[objective.Id]
	assert.True(t, ok, "Objective should be found in matches")
	match, ok := objMatches[event.Teams[0].Id]
	assert.True(t, ok, "Team1 still has a match")
	if !ok {
		return
	}

	assert.InDelta(t, now.Unix(), match.Timestamp.Unix(), 1, "match should have the timestamp of the match when it was first found")
	assert.Equal(t, event.Teams[0].Users[0].Id, match.UserId, "match should be for user1 of team1 since that was the first match found")
}

func TestAggregateMatchesEarliestFreshGetCorrectCompletionTime(t *testing.T) {
	// this tests that trading an item to a player in the same team will not keep the finishing time and player of the match when it was first scored
	event := SetUp()
	// defer TearDown()
	objective := &repository.Objective{
		Name:           "objective1",
		CountingMethod: repository.CountingMethodFirstFreshCompletion,
		RequiredAmount: 100,
		ParentId:       &event.Objectives[0].Id,
		ObjectiveType:  repository.ObjectiveTypeItem,
		TrackedValue:   repository.TrackedValueStackSize,
		SyncStatus:     repository.SyncStatusSynced,
		EventId:        event.Id,
	}
	err := db.Create(objective).Error
	if err != nil {
		t.Errorf("Error creating objective: %v", err)
	}
	now := time.Now()
	stashChanges := []*repository.StashChange{
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now,
		},
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now.Add(time.Hour),
		},
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now.Add(2 * time.Hour),
		},
	}
	db.Create(stashChanges)

	objectiveMatches := []*repository.ObjectiveMatch{
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now,
			Number:        20,
			UserId:        &event.Teams[0].Users[0].Id,
			TeamId:        event.Teams[0].Id,
			StashChangeId: &stashChanges[0].Id,
		},
		// finished the objective in the second stash change
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now.Add(time.Hour),
			Number:        101,
			UserId:        &event.Teams[0].Users[0].Id,
			TeamId:        event.Teams[0].Id,
			StashChangeId: &stashChanges[1].Id,
		},
		{
			ObjectiveId:   objective.Id,
			Timestamp:     now.Add(2 * time.Hour),
			Number:        200,
			UserId:        &event.Teams[0].Users[0].Id,
			TeamId:        event.Teams[0].Id,
			StashChangeId: &stashChanges[2].Id,
		},
	}
	db.Create(objectiveMatches)

	matches := AggregateMatches(db, event, []*repository.Objective{objective})
	objMatches, ok := matches[objective.Id]
	assert.True(t, ok, "Objective should be found in matches")
	match, ok := objMatches[event.Teams[0].Id]
	assert.True(t, ok, "Team1 has a match")
	if !ok {
		return
	}

	assert.InDelta(t, now.Add(time.Hour).Unix(), match.Timestamp.Unix(), 1, "match should have the timestamp of completion")
}

func TestAggregateMatchesInBetweenTimestamps(t *testing.T) {
	// this tests that an objective that has the aggregation type of IN_BETWEEN_TIMESTAMPS will only be counted as finished if the item
	// is found in the stash change between the timestamps
	event := SetUp()
	defer TearDown()
	now := time.Now()
	timeStart := now.Add(-time.Hour)
	timeEnd := now.Add(2 * time.Hour)

	objective := &repository.Objective{
		Name:           "objective1",
		CountingMethod: repository.CountingMethodValueChangeInWindow,
		RequiredAmount: 1,
		ParentId:       &event.Objectives[0].Id,
		ObjectiveType:  repository.ObjectiveTypeItem,
		TrackedValue:   repository.TrackedValueStackSize,
		SyncStatus:     repository.SyncStatusSynced,
		ValidFrom:      &timeStart,
		ValidTo:        &timeEnd,
		EventId:        event.Id,
	}
	err := db.Create(objective).Error
	if err != nil {
		t.Errorf("Error creating objective: %v", err)
	}
	stashChanges := []*repository.StashChange{
		{
			StashId:   "stash1",
			EventId:   event.Id,
			Timestamp: now,
		},
	}
	db.Create(stashChanges)
	getMatch := func(t time.Time, num int) *repository.ObjectiveMatch {
		return &repository.ObjectiveMatch{
			ObjectiveId:   objective.Id,
			Timestamp:     t,
			Number:        num,
			UserId:        &event.Teams[0].Users[0].Id,
			TeamId:        event.Teams[0].Id,
			StashChangeId: &stashChanges[0].Id,
		}
	}

	objectiveMatches := []*repository.ObjectiveMatch{
		getMatch(timeStart.Add(-time.Minute), 1),
		getMatch(timeStart.Add(time.Minute), 2),
		getMatch(now, 12),
		getMatch(timeEnd.Add(-time.Minute), 10),
		getMatch(timeEnd.Add(time.Minute), 11),
	}
	db.Create(objectiveMatches)

	matches := AggregateMatches(db, event, []*repository.Objective{objective})
	assert.Equal(t, 9, matches[objective.Id][event.Teams[0].Id].Number, "Number should be 9 since its the difference between the first and last timestamp")
}
