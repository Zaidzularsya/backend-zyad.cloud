package domain

import (
	"slices"
	"testing"
)

func labels(options []StatusOption) []string {
	out := []string{}
	for _, o := range options {
		out = append(out, o.LabelID())
	}
	return out
}

func TestNextAndCorrectionOptions(t *testing.T) {
	for _, tc := range []struct {
		name          string
		app           Application
		next, correct []string
	}{
		{"terdaftar", Application{Status: StatusRegistered}, []string{"Ikut Seleksi", "Belum Diterima", "Mengundurkan Diri"}, []string{}},
		{
			"diterima dari seleksi", Application{Status: StatusAccepted, Previous: StatusInvited},
			[]string{"Tim Proyek", "Pendengar", "Mengundurkan Diri"},
			[]string{"Ikut Seleksi", "Cadangan", "Belum Diterima", "Mengundurkan Diri"},
		},
		{
			"diterima dari cadangan", Application{Status: StatusAccepted, Previous: StatusWaitlisted},
			[]string{"Tim Proyek", "Pendengar", "Mengundurkan Diri"},
			[]string{"Cadangan", "Belum Diterima", "Mengundurkan Diri"},
		},
		{
			"diterima, data lama", Application{Status: StatusAccepted},
			[]string{"Tim Proyek", "Pendengar", "Mengundurkan Diri"},
			[]string{"Ikut Seleksi", "Cadangan", "Belum Diterima", "Mengundurkan Diri"},
		},
		{
			"tim proyek", Application{Status: StatusProject, Previous: StatusAccepted},
			[]string{"Lulus L1 Asisten", "Lulus L2 Pelaksana", "Alumni", "Mengundurkan Diri"},
			[]string{"Diterima", "Pendengar", "Mengundurkan Diri"},
		},
		{
			"lulus L1", Application{Status: StatusGraduated, Level: LevelL1, Previous: StatusProject},
			[]string{}, []string{"Tim Proyek", "Lulus L2 Pelaksana", "Alumni", "Mengundurkan Diri"},
		},
		{
			"alumni dari pendengar", Application{Status: StatusAlumni, Previous: StatusListener},
			[]string{}, []string{"Pendengar", "Mengundurkan Diri"},
		},
	} {
		if got := labels(tc.app.Status.NextOptions()); !slices.Equal(got, tc.next) {
			t.Errorf("%s next = %v, want %v", tc.name, got, tc.next)
		}
		if got := labels(tc.app.CorrectionOptions()); !slices.Equal(got, tc.correct) {
			t.Errorf("%s corrections = %v, want %v", tc.name, got, tc.correct)
		}
	}
}

// Every reachable state must keep a usable previous status, also after repeated corrections.
func TestCorrectionsStayConsistent(t *testing.T) {
	seen := map[Application]bool{}
	var walk func(a Application)
	walk = func(a Application) {
		if seen[a] {
			return
		}
		seen[a] = true
		if (a.Status == StatusGraduated) != (a.Level != LevelNone) {
			t.Fatalf("level does not match status: %+v", a)
		}
		if a.Status != StatusRegistered && len(a.CorrectionOptions()) == 0 {
			t.Fatalf("%s cannot be corrected", a.Status)
		}
		for correction, options := range map[bool][]StatusOption{false: a.Status.NextOptions(), true: a.CorrectionOptions()} {
			for _, o := range options {
				if o.Status == a.Status && o.Level == a.Level {
					t.Fatalf("%s offers itself", a.Status)
				}
				walk(Application{Status: o.Status, Level: o.Level, Previous: a.PreviousAfter(o, correction)})
			}
		}
	}
	walk(Application{Status: StatusRegistered})
	reached := map[ApplicationStatus]bool{}
	for a := range seen {
		reached[a.Status] = true
	}
	if len(reached) != len(ApplicationStatuses) {
		t.Fatalf("reached %d of %d statuses", len(reached), len(ApplicationStatuses))
	}
}

func TestParticipantAccessPerStatus(t *testing.T) {
	none, sel, class, all := []ProgramPhase(nil), selectionOnly, untilClass, allPhases
	for status, want := range map[ApplicationStatus]ParticipantAccess{
		StatusRegistered: {none, none, false, ForumOfficialOnly},
		StatusInvited:    {sel, sel, true, ForumOfficialOnly},
		StatusWaitlisted: {none, none, false, ForumOfficialOnly},
		StatusAccepted:   {all, class, true, ForumWrite},
		StatusProject:    {all, all, true, ForumWrite},
		StatusListener:   {all, class, true, ForumWrite},
		StatusGraduated:  {all, all, false, ForumRead},
		StatusAlumni:     {all, all, false, ForumRead},
		StatusRejected:   {none, none, false, ForumOfficialOnly},
		StatusWithdrawn:  {none, none, false, ForumOfficialOnly},
	} {
		got := status.Access()
		if !slices.Equal(got.Materials, want.Materials) || !slices.Equal(got.Tasks, want.Tasks) || got.Submit != want.Submit || got.Forum != want.Forum {
			t.Errorf("%s = %+v, want %+v", status, got, want)
		}
		if status.LabelID() == string(status) {
			t.Errorf("%s has no label", status)
		}
	}
	if got := StatusesThatSubmit(PhaseProject); !slices.Equal(got, []string{"project"}) {
		t.Errorf("project work expected from %v", got)
	}
}
