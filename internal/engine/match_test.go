package engine

import (
	"testing"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/tracearr"
)

func TestMatchesStream(t *testing.T) {
	show := &arr.ParsedRelease{
		Media: &arr.MediaRef{Title: "The Expanse", TvdbID: 280619},
		Items: []arr.MediaItem{{Season: 2, Episode: 5}},
	}
	ep := tracearr.Stream{MediaType: "episode", ShowTitle: "The Expanse", SeasonNumber: 2, EpisodeNumber: 5}
	other := ep
	other.EpisodeNumber = 6

	if !MatchesStream(arr.Sonarr, show, ep, "item") {
		t.Error("same episode by title should match")
	}
	if MatchesStream(arr.Sonarr, show, other, "item") {
		t.Error("different episode should not match at item scope")
	}
	if !MatchesStream(arr.Sonarr, show, other, "series") {
		t.Error("different episode should match at series scope")
	}

	movie := &arr.ParsedRelease{Media: &arr.MediaRef{Title: "Dune: Part Two", Year: 2024, TmdbID: 693134}}
	if !MatchesStream(arr.Radarr, movie, tracearr.Stream{MediaType: "movie", TmdbID: 693134}, "item") {
		t.Error("tmdb id should match")
	}
	if !MatchesStream(arr.Radarr, movie, tracearr.Stream{MediaType: "movie", MediaTitle: "Dune Part Two", Year: 2024}, "item") {
		t.Error("normalized title + year should match")
	}
	if MatchesStream(arr.Radarr, movie, tracearr.Stream{MediaType: "movie", MediaTitle: "Dune", Year: 2021}, "item") {
		t.Error("different movie should not match")
	}
}
