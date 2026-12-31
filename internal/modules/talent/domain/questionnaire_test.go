package domain

import (
	"strings"
	"testing"
)

func sampleQuestions() []QuestionnaireQuestion {
	return []QuestionnaireQuestion{
		{ID: "a", Question: "Pernah pakai Git?", Type: QuestionSingleChoice, Required: true, Options: []string{"Ya", "Tidak"}, Correct: []string{"Ya"}, Points: 10},
		{ID: "b", Question: "Perintah yang dipakai", Type: QuestionMultiChoice, Required: true, Options: []string{"commit", "push", "makan"}, Correct: []string{"commit", "push"}, Points: 20,
			ShowIf: &QuestionCondition{QuestionID: "a", Operator: "equals", Value: "Ya"}},
		{ID: "c", Question: "Ceritakan", Type: QuestionTextarea, Points: 10},
	}
}

func TestValidateQuestionnaire(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(qs []QuestionnaireQuestion, cfg *TaskConfig) []QuestionnaireQuestion
		published bool
		wantErr   string
	}{
		{"valid", func(q []QuestionnaireQuestion, _ *TaskConfig) []QuestionnaireQuestion { return q }, true, ""},
		{"empty published", func(_ []QuestionnaireQuestion, _ *TaskConfig) []QuestionnaireQuestion { return nil }, true, "minimal satu"},
		{"empty draft", func(_ []QuestionnaireQuestion, _ *TaskConfig) []QuestionnaireQuestion { return nil }, false, ""},
		{"duplicate id", func(q []QuestionnaireQuestion, _ *TaskConfig) []QuestionnaireQuestion { q[2].ID = "a"; return q }, false, "ganda"},
		{"condition must point backwards", func(q []QuestionnaireQuestion, _ *TaskConfig) []QuestionnaireQuestion {
			q[0], q[1] = q[1], q[0]
			return q
		}, false, "sebelumnya"},
		{"key outside options", func(q []QuestionnaireQuestion, _ *TaskConfig) []QuestionnaireQuestion {
			q[0].Correct = []string{"Mungkin"}
			return q
		}, true, "kunci"},
		{"auto needs a key", func(q []QuestionnaireQuestion, c *TaskConfig) []QuestionnaireQuestion {
			c.ScoringMode = ScoringAuto
			return q[2:]
		}, true, "otomatis"},
		{"unknown section", func(q []QuestionnaireQuestion, _ *TaskConfig) []QuestionnaireQuestion { q[0].SectionID = "x"; return q }, false, "bagian"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &TaskConfig{}
			err := ValidateQuestionnaire(tc.mutate(sampleQuestions(), cfg), cfg, tc.published)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestCleanAnswersSkipsHiddenAndChecksValues(t *testing.T) {
	qs := sampleQuestions()
	got, err := CleanAnswers(qs, AnswerMap{"a": {"Tidak"}, "b": {"commit"}, "unknown": {"x"}}, true)
	if err != nil {
		t.Fatalf("hidden required question must not block: %v", err)
	}
	if len(got) != 1 || got["a"][0] != "Tidak" {
		t.Fatalf("hidden and unknown answers must be dropped, got %v", got)
	}
	if _, err := CleanAnswers(qs, AnswerMap{"a": {"Ya"}}, true); err == nil {
		t.Fatal("visible required question must be enforced")
	}
	if _, err := CleanAnswers(qs, AnswerMap{"a": {"Ya"}}, false); err != nil {
		t.Fatalf("draft may be incomplete: %v", err)
	}
	if _, err := CleanAnswers(qs, AnswerMap{"a": {"Lainnya"}}, false); err == nil {
		t.Fatal("unknown option must be rejected")
	}
	link := []QuestionnaireQuestion{{ID: "l", Type: QuestionLink}}
	if _, err := CleanAnswers(link, AnswerMap{"l": {"javascript:alert(1)"}}, true); err == nil {
		t.Fatal("non-http link must be rejected")
	}
}

func TestScoring(t *testing.T) {
	qs := sampleQuestions()
	all := AnswerMap{"a": {"Ya"}, "b": {"push", "commit"}, "c": {"cerita"}}
	if _, earned, max := AutoScore(qs, all); earned != 30 || max != 30 {
		t.Fatalf("order must not matter: %d/%d", earned, max)
	}
	if s, earned, _ := AutoScore(qs, AnswerMap{"a": {"Ya"}, "b": {"commit"}}); earned != 10 || s["b"] != 0 {
		t.Fatalf("partial multi choice earns nothing: %v", s)
	}
	if _, _, max := AutoScore(qs, AnswerMap{"a": {"Tidak"}}); max != 10 {
		t.Fatalf("hidden question must not count, max=%d", max)
	}
	if _, total, err := ManualScore(qs, all, map[string]int{"a": 10, "b": 5, "c": 5}); err != nil || total != 50 {
		t.Fatalf("want 50, got %d (%v)", total, err)
	}
	if _, _, err := ManualScore(qs, all, map[string]int{"a": 10, "b": 5}); err == nil {
		t.Fatal("missing points must be rejected")
	}
	if _, _, err := ManualScore(qs, all, map[string]int{"a": 11, "b": 5, "c": 5}); err == nil {
		t.Fatal("points above maximum must be rejected")
	}
}

func TestCheckQuestionsStillMatch(t *testing.T) {
	before := sampleQuestions()
	reordered := []QuestionnaireQuestion{before[2], before[0], before[1], {ID: "new", Type: QuestionText}}
	if err := CheckQuestionsStillMatch(before, reordered); err != nil {
		t.Fatalf("reorder and add are safe: %v", err)
	}
	if CheckQuestionsStillMatch(before, before[1:]) == nil {
		t.Fatal("removing an answered question must fail")
	}
	renamed := sampleQuestions()
	renamed[0].Options = []string{"Iya", "Tidak"}
	if CheckQuestionsStillMatch(before, renamed) == nil {
		t.Fatal("renaming a used option must fail")
	}
}

func TestPublicQuestionsHidesKey(t *testing.T) {
	src := sampleQuestions()
	src[2].Rubric = "rahasia"
	pub := PublicQuestions(src)
	if pub[0].Correct != nil || pub[2].Rubric != "" {
		t.Fatal("answer key or rubric leaked")
	}
	if src[0].Correct == nil {
		t.Fatal("source must stay untouched")
	}
}
