package handler

import (
	"slices"
	"testing"

	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
)

func TestEpisodeMergeImportsSelectedEpisodesInOrder(t *testing.T) {
	const first = "/media/11111111111111111111111111111111.mp4"
	const third = "/media/33333333333333333333333333333333.mp4"
	p := &domain.Project{ID: "project", CreationMode: "whole", Ratio: "16:9", Episodes: []domain.Episode{
		{ID: "one", Export: &domain.Export{Video: first}},
		{ID: "two"},
		{ID: "three", Shots: []domain.Shot{{ID: "shot", Video: third, SourceStart: 2, Duration: 4}}},
	}}
	draft, err := mergeFromEpisodes(p, []string{"three", "one"})
	if err != nil {
		t.Fatal(err)
	}
	board, err := canvas.Normalize(mustMarshal(draft.Board), p, false)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := canvas.ResolveRun(&domain.Project{Canvas: &board}, domain.EpisodeMergeTimelineID)
	if err != nil || !slices.Equal(spec.Videos, []string{first, third}) || len(spec.JoinClips) != 2 || spec.JoinClips[1].Start != 2 || spec.JoinClips[1].End != 6 {
		t.Fatalf("merge resolved to %+v (%v)", spec, err)
	}
	if _, err := mergeFromEpisodes(p, []string{"one", "two"}); err == nil {
		t.Fatal("accepted an episode without video")
	}
}
