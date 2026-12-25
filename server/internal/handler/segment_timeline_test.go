package handler

import (
	"encoding/json"
	"slices"
	"testing"

	"qianfilm/internal/domain"
)

func TestSegmentTimelineReordersShotsAndKeepsCaptionsOnTheirShot(t *testing.T) {
	episode := &domain.Episode{
		Shots:         []domain.Shot{{ID: "a", Duration: 4}, {ID: "b", Duration: 6}, {ID: "c", Duration: 3}},
		VideoSegments: []domain.ShotIDs{{"a", "b"}},
		Export:        &domain.Export{Video: "/media/old.mp4"},
	}
	edit := editorReq{Operation: "segment-subtitles", SegmentID: "a", ShotOrder: []string{"b", "a"}, Captions: []shotCaptions{
		{ShotID: "a", Cues: json.RawMessage(`[{"text":"one","start":1,"end":2}]`)},
	}}
	if err := editEpisode(episode, edit); err != nil {
		t.Fatal(err)
	}
	got := []string{episode.Shots[0].ID, episode.Shots[1].ID, episode.Shots[2].ID}
	if !slices.Equal(got, []string{"b", "a", "c"}) || !slices.Equal(episode.VideoSegments[0], domain.ShotIDs{"b", "a"}) || episode.Export != nil {
		t.Fatalf("episode order, segment or export not updated: %+v", episode)
	}
	if len(episode.Shots[0].Subtitles) != 0 || len(episode.Shots[1].Subtitles) != 1 {
		t.Fatal("captions did not stay with their shot")
	}
	if err := editEpisode(episode, editorReq{Operation: "segment-subtitles", SegmentID: "b", ShotOrder: []string{"c", "b"}}); err == nil {
		t.Fatal("accepted a shot from another segment")
	}
}

func TestSegmentTimelineUpdatesOnlyTheEditedAudioTrack(t *testing.T) {
	episode := &domain.Episode{Shots: []domain.Shot{{ID: "a", Duration: 6}}, Delivery: map[string]any{
		"subtitleMode": "sidecar", "resolution": 1080,
		"music": map[string]any{"url": "/media/11111111-1111-1111-1111-111111111111.mp3"},
	}}
	edit := editorReq{Operation: "segment-subtitles", SegmentID: "a", AudioTracks: map[string]json.RawMessage{
		"voice": json.RawMessage(`{"url":"/media/22222222-2222-2222-2222-222222222222.wav","start":2,"sourceStart":1,"duration":3}`),
	}}
	if err := editEpisode(episode, edit); err != nil {
		t.Fatal(err)
	}
	delivery := episode.Delivery.(map[string]any)
	voice := delivery["voice"].(map[string]any)
	if voice["start"] != 2.0 || voice["sourceStart"] != 1.0 || voice["duration"] != 3.0 || delivery["music"] == nil || delivery["subtitleMode"] != "sidecar" || delivery["resolution"] != 1080 {
		t.Fatalf("unexpected delivery after editing audio: %+v", delivery)
	}
	edit.AudioTracks["voice"] = json.RawMessage(`null`)
	if err := editEpisode(episode, edit); err != nil || delivery["voice"] != nil || delivery["music"] == nil {
		t.Fatalf("deleting one audio track removed other settings: %+v (%v)", delivery, err)
	}
}

func TestEpisodeTimelineSavesAcrossSegments(t *testing.T) {
	episode := &domain.Episode{
		Shots:         []domain.Shot{{ID: "a", Duration: 4}, {ID: "b", Duration: 6}, {ID: "c", Duration: 3}, {ID: "d", Duration: 5}},
		VideoSegments: []domain.ShotIDs{{"a", "b"}, {"c", "d"}},
	}
	edit := editorReq{
		Operation: "episode-subtitles",
		ShotOrder: []string{"b", "c", "a", "d"},
		Captions: []shotCaptions{
			{ShotID: "a", Cues: json.RawMessage(`[{"text":"first segment","start":1,"end":2}]`)},
			{ShotID: "c", Cues: json.RawMessage(`[{"text":"second segment","start":0,"end":1}]`)},
		},
	}
	if err := editEpisode(episode, edit); err == nil || len(episode.Shots[0].Subtitles) != 0 {
		t.Fatal("a move across segments must be rejected before applying the subtitles")
	}
	edit.ShotOrder = []string{"b", "a", "d", "c"}
	if err := editEpisode(episode, edit); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(episode.VideoSegments[0], domain.ShotIDs{"b", "a"}) || !slices.Equal(episode.VideoSegments[1], domain.ShotIDs{"d", "c"}) {
		t.Fatalf("segment boundaries changed: %v", episode.VideoSegments)
	}
	for _, index := range []int{1, 3} {
		if len(episode.Shots[index].Subtitles) != 1 {
			t.Fatalf("missing saved subtitles on shot %s", episode.Shots[index].ID)
		}
	}
}
