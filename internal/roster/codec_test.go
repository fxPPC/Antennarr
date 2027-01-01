package roster

import (
	"testing"

	"antennarr/internal/catalog"
)

func TestClaimedPrimaryAndUnknownCodecDoNotHideMatchingReserve(t *testing.T) {
	s, ch, cs, probe, tr := fixture(t)
	s.Store.EnableRosters(catalog.RosterPolicy{Target: 3, Preference: "stability", Race: 5})
	for i, codec := range []string{"h264", "hevc", ""} {
		if err := s.Store.Record(cs[i].StreamID, catalog.Result{Success: true, Codec: codec}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Store.DB.Exec("UPDATE streams SET codec='h264' WHERE id=?", cs[3].StreamID); err != nil {
		t.Fatal(err)
	}
	release, ok := s.ClaimPlayback(cs[0].StreamID)
	if !ok {
		t.Fatal("could not claim primary")
	}
	defer release()
	if pool, err := s.Candidates(ch, false); err != nil || len(pool) != 2 {
		t.Fatalf("unexpected normal pool: %d members, %v", len(pool), err)
	}
	pool, err := s.CandidatesForCodec(ch, "h264")
	if err != nil || len(pool) != 3 || pool[2].StreamID != cs[3].StreamID {
		t.Fatalf("compatible standby hidden by stale or claimed tag: %d members, %v", len(pool), err)
	}
	if probe.calls.Load() != 0 || tr.calls.Load() != 0 {
		t.Fatal("standby selection probed a source")
	}
}

func TestCodecReservesDoNotChangeNormalAcquisition(t *testing.T) {
	s, ch, cs, probe, tr := fixture(t)
	for _, c := range cs[:2] {
		if err := s.Store.Record(c.StreamID, catalog.Result{Success: true, Codec: "hevc"}); err != nil {
			t.Fatal(err)
		}
	}
	// Only the last reserve matches, outside a one-entry queue window.
	if _, err := s.Store.DB.Exec("UPDATE streams SET codec='h264' WHERE id=?", cs[3].StreamID); err != nil {
		t.Fatal(err)
	}
	for _, healthy := range []bool{false, true} {
		if pool, err := s.Candidates(ch, healthy); err != nil || len(pool) != 2 {
			t.Fatalf("ordinary playback changed: %d members, %v", len(pool), err)
		}
	}
	if pool, err := s.CandidatesForCodec(ch, "hevc"); err != nil || len(pool) != 2 {
		t.Fatalf("matching roster expanded: %d members, %v", len(pool), err)
	}
	if pool, err := s.Store.PlaybackFallbacksForCodec(ch, 1, "h264"); err != nil || len(pool) != 1 || pool[0].StreamID != cs[3].StreamID {
		t.Fatal("matching reserve hidden behind queue limit", err)
	}
	if pool, err := s.CandidatesForCodec(ch, "h264"); err != nil || len(pool) != 4 || pool[2].StreamID != cs[3].StreamID {
		t.Fatalf("full roster blocked matching reserve: %d members, %v", len(pool), err)
	}
	release, ok := s.ClaimPlayback(cs[3].StreamID)
	if !ok {
		t.Fatal("missing claim")
	}
	defer release()
	if pool, err := s.CandidatesForCodec(ch, "h264"); err != nil || len(pool) != 3 || pool[2].StreamID != cs[2].StreamID {
		t.Fatalf("claim ignored: %d members, %v", len(pool), err)
	}
	if rows, err := s.Store.RosterMembers(ch); err != nil || len(rows) != 2 || probe.calls.Load() != 0 || tr.calls.Load() != 0 {
		t.Fatal("selection changed membership or probed a source")
	}
}
