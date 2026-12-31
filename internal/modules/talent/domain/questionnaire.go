package domain

import (
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	QuestionText         = "text"
	QuestionTextarea     = "textarea"
	QuestionSingleChoice = "single_choice"
	QuestionMultiChoice  = "multi_choice"
	QuestionScale        = "scale"
	QuestionLink         = "link"
	QuestionCode         = "code"

	ScoringNone   = "none"
	ScoringAuto   = "auto"
	ScoringManual = "manual"

	LayoutScroll = "scroll"
	LayoutStep   = "step"

	maxQuestions    = 100
	maxOptions      = 30
	maxAnswerLength = 10000
)

// QuestionCondition shows a question only when an earlier answer matches.
type QuestionCondition struct {
	QuestionID string `json:"question_id"`
	Operator   string `json:"operator"` // equals | not_equals
	Value      string `json:"value"`
}

type QuestionnaireQuestion struct {
	ID            string             `json:"id"`
	SectionID     string             `json:"section_id,omitempty"`
	Question      string             `json:"question"`
	Help          string             `json:"help,omitempty"`
	Type          string             `json:"type"`
	Required      bool               `json:"required"`
	Options       []string           `json:"options,omitempty"`
	Correct       []string           `json:"correct,omitempty"` // answer key, never sent to talents
	Points        int                `json:"points,omitempty"`
	Rubric        string             `json:"rubric,omitempty"` // grading guide, never sent to talents
	ScaleMax      int                `json:"scale_max,omitempty"`
	ScaleMinLabel string             `json:"scale_min_label,omitempty"`
	ScaleMaxLabel string             `json:"scale_max_label,omitempty"`
	ShowIf        *QuestionCondition `json:"show_if,omitempty"`
}

type QuestionnaireSection struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// TaskConfig holds settings that only apply to some task kinds.
type TaskConfig struct {
	// Questionnaire
	ScoringMode string                 `json:"scoring_mode,omitempty"`
	Layout      string                 `json:"layout,omitempty"`
	Closed      bool                   `json:"closed,omitempty"`
	Sections    []QuestionnaireSection `json:"sections,omitempty"`
	// Project requirement
	Constraints  string `json:"constraints,omitempty"`
	Architecture string `json:"architecture,omitempty"`
}

type AnswerMap map[string][]string

func (q QuestionnaireQuestion) isChoice() bool {
	return q.Type == QuestionSingleChoice || q.Type == QuestionMultiChoice
}

func (q QuestionnaireQuestion) autoScored() bool {
	return q.isChoice() && len(q.Correct) > 0 && q.Points > 0
}

// EnsureQuestionIDs fills missing ids by position, matching migration 000221.
func EnsureQuestionIDs(qs []QuestionnaireQuestion) {
	for i := range qs {
		if strings.TrimSpace(qs[i].ID) == "" {
			qs[i].ID = "q" + strconv.Itoa(i+1)
		}
	}
}

// ValidateQuestionnaire normalizes the definition in place. Drafts may be incomplete;
// anything a talent can open must be answerable.
func ValidateQuestionnaire(qs []QuestionnaireQuestion, cfg *TaskConfig, published bool) error {
	if cfg.ScoringMode == "" {
		cfg.ScoringMode = ScoringNone
	}
	if !slices.Contains([]string{ScoringNone, ScoringAuto, ScoringManual}, cfg.ScoringMode) {
		return fmt.Errorf("mode penilaian tidak valid")
	}
	if cfg.Layout == "" {
		cfg.Layout = LayoutScroll
	}
	if cfg.Layout != LayoutScroll && cfg.Layout != LayoutStep {
		return fmt.Errorf("tampilan kuesioner tidak valid")
	}
	if len(qs) > maxQuestions {
		return fmt.Errorf("maksimal %d pertanyaan", maxQuestions)
	}
	if published && len(qs) == 0 {
		return fmt.Errorf("tambahkan minimal satu pertanyaan sebelum menayangkan kuesioner")
	}
	if len(cfg.Sections) > maxQuestions {
		return fmt.Errorf("maksimal %d bagian", maxQuestions)
	}
	sections := make(map[string]bool, len(cfg.Sections))
	for _, s := range cfg.Sections {
		if s.ID == "" || sections[s.ID] {
			return fmt.Errorf("ID bagian kosong atau ganda")
		}
		sections[s.ID] = true
	}

	EnsureQuestionIDs(qs)
	seen := make(map[string]QuestionnaireQuestion, len(qs))
	hasKey := false
	for i := range qs {
		q := &qs[i]
		no := i + 1
		q.Question = strings.TrimSpace(q.Question)
		if _, dup := seen[q.ID]; dup {
			return fmt.Errorf("ID pertanyaan nomor %d ganda", no)
		}
		if q.SectionID != "" && !sections[q.SectionID] {
			return fmt.Errorf("bagian untuk pertanyaan nomor %d tidak ditemukan", no)
		}
		if len(q.Question) > 2000 || len(q.Help) > 2000 || len(q.Rubric) > 2000 {
			return fmt.Errorf("teks pertanyaan nomor %d terlalu panjang", no)
		}
		if q.Points < 0 || q.Points > 100 {
			return fmt.Errorf("poin pertanyaan nomor %d harus 0 sampai 100", no)
		}
		if published && q.Question == "" {
			return fmt.Errorf("pertanyaan nomor %d belum diisi", no)
		}
		switch q.Type {
		case QuestionText, QuestionTextarea, QuestionLink, QuestionCode:
			q.Options, q.Correct = nil, nil
		case QuestionScale:
			q.Options, q.Correct = nil, nil
			if q.ScaleMax == 0 {
				q.ScaleMax = 5
			}
			if q.ScaleMax < 2 || q.ScaleMax > 10 {
				return fmt.Errorf("skala pertanyaan nomor %d harus 2 sampai 10", no)
			}
		case QuestionSingleChoice, QuestionMultiChoice:
			if err := validateOptions(q, no, published); err != nil {
				return err
			}
		default:
			return fmt.Errorf("tipe pertanyaan nomor %d tidak dikenal", no)
		}
		if q.ShowIf != nil {
			src, ok := seen[q.ShowIf.QuestionID]
			if !ok {
				return fmt.Errorf("syarat tampil pertanyaan nomor %d harus merujuk pertanyaan sebelumnya", no)
			}
			if !src.isChoice() && src.Type != QuestionScale {
				return fmt.Errorf("syarat tampil pertanyaan nomor %d harus merujuk pilihan atau skala", no)
			}
			if q.ShowIf.Operator != "equals" && q.ShowIf.Operator != "not_equals" {
				return fmt.Errorf("operator syarat pertanyaan nomor %d tidak valid", no)
			}
			if published && !validChoiceValue(src, q.ShowIf.Value) {
				return fmt.Errorf("nilai syarat pertanyaan nomor %d tidak ada pada pertanyaan rujukan", no)
			}
		}
		hasKey = hasKey || q.autoScored()
		seen[q.ID] = *q
	}
	if published && cfg.ScoringMode == ScoringAuto && !hasKey {
		return fmt.Errorf("penilaian otomatis butuh minimal satu soal pilihan dengan kunci jawaban dan poin")
	}
	return nil
}

func validateOptions(q *QuestionnaireQuestion, no int, published bool) error {
	if len(q.Options) > maxOptions {
		return fmt.Errorf("pertanyaan nomor %d maksimal %d opsi", no, maxOptions)
	}
	seen := make(map[string]bool, len(q.Options))
	for i := range q.Options {
		q.Options[i] = strings.TrimSpace(q.Options[i])
		opt := q.Options[i]
		if !published && opt == "" {
			continue
		}
		if opt == "" || len(opt) > 500 {
			return fmt.Errorf("opsi pada pertanyaan nomor %d kosong atau terlalu panjang", no)
		}
		if seen[opt] {
			return fmt.Errorf("opsi pada pertanyaan nomor %d ganda", no)
		}
		seen[opt] = true
	}
	if published && len(q.Options) < 2 {
		return fmt.Errorf("pertanyaan nomor %d butuh minimal dua opsi", no)
	}
	for i := range q.Correct {
		q.Correct[i] = strings.TrimSpace(q.Correct[i])
		if !seen[q.Correct[i]] {
			return fmt.Errorf("kunci jawaban nomor %d tidak ada pada opsi", no)
		}
	}
	if q.Type == QuestionSingleChoice && len(q.Correct) > 1 {
		return fmt.Errorf("pertanyaan nomor %d hanya boleh punya satu kunci jawaban", no)
	}
	return nil
}

func validChoiceValue(q QuestionnaireQuestion, value string) bool {
	if q.Type == QuestionScale {
		n, err := strconv.Atoi(value)
		return err == nil && n >= 1 && n <= q.ScaleMax
	}
	return slices.Contains(q.Options, value)
}

// CleanAnswers keeps answers to visible questions only and checks each value.
// requireAll enforces mandatory questions (final submission).
func CleanAnswers(qs []QuestionnaireQuestion, in AnswerMap, requireAll bool) (AnswerMap, error) {
	out := make(AnswerMap, len(in))
	for i, q := range qs {
		if !questionVisible(q, out) {
			continue
		}
		values := make([]string, 0, len(in[q.ID]))
		for _, v := range in[q.ID] {
			if strings.TrimSpace(v) == "" {
				continue
			}
			if q.Type != QuestionCode {
				v = strings.TrimSpace(v)
			}
			if !slices.Contains(values, v) {
				values = append(values, v)
			}
		}
		if len(values) == 0 {
			if requireAll && q.Required {
				return nil, fmt.Errorf("pertanyaan nomor %d wajib diisi", i+1)
			}
			continue
		}
		if q.Type != QuestionMultiChoice && len(values) > 1 {
			return nil, fmt.Errorf("pertanyaan nomor %d hanya menerima satu jawaban", i+1)
		}
		for _, v := range values {
			if len(v) > maxAnswerLength {
				return nil, fmt.Errorf("jawaban nomor %d terlalu panjang", i+1)
			}
			if (q.isChoice() || q.Type == QuestionScale) && !validChoiceValue(q, v) {
				return nil, fmt.Errorf("pilihan pada pertanyaan nomor %d sudah tidak tersedia", i+1)
			}
			if q.Type == QuestionLink && requireAll && !isHTTPURL(v) {
				return nil, fmt.Errorf("jawaban nomor %d harus tautan http:// atau https://", i+1)
			}
		}
		out[q.ID] = values
	}
	return out, nil
}

func questionVisible(q QuestionnaireQuestion, answers AnswerMap) bool {
	if q.ShowIf == nil {
		return true
	}
	values := answers[q.ShowIf.QuestionID]
	if len(values) == 0 {
		return false
	}
	has := slices.Contains(values, q.ShowIf.Value)
	if q.ShowIf.Operator == "not_equals" {
		return !has
	}
	return has
}

func isHTTPURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// AutoScore grades keyed choice questions. max counts only the visible keyed ones.
func AutoScore(qs []QuestionnaireQuestion, answers AnswerMap) (scores map[string]int, earned, max int) {
	scores = make(map[string]int)
	for _, q := range qs {
		if !q.autoScored() || !questionVisible(q, answers) {
			continue
		}
		max += q.Points
		got := slices.Sorted(slices.Values(answers[q.ID]))
		want := slices.Sorted(slices.Values(q.Correct))
		scores[q.ID] = 0
		if slices.Equal(got, want) {
			scores[q.ID] = q.Points
			earned += q.Points
		}
	}
	return scores, earned, max
}

// ManualScore converts per-question points given by a mentor to 0-100.
func ManualScore(qs []QuestionnaireQuestion, answers AnswerMap, given map[string]int) (map[string]int, int, error) {
	clean := make(map[string]int)
	earned, max := 0, 0
	for i, q := range qs {
		if q.Points <= 0 || !questionVisible(q, answers) {
			continue
		}
		max += q.Points
		p, ok := given[q.ID]
		if !ok {
			return nil, 0, fmt.Errorf("poin pertanyaan nomor %d belum diisi", i+1)
		}
		if p < 0 || p > q.Points {
			return nil, 0, fmt.Errorf("poin pertanyaan nomor %d harus 0 sampai %d", i+1, q.Points)
		}
		clean[q.ID] = p
		earned += p
	}
	if max == 0 {
		return nil, 0, fmt.Errorf("kuesioner ini tidak punya soal berpoin")
	}
	return clean, Percent(earned, max), nil
}

func Percent(earned, max int) int {
	if max <= 0 {
		return 0
	}
	return int(math.Round(float64(earned) * 100 / float64(max)))
}

// CheckQuestionsStillMatch rejects edits that would orphan answers already submitted.
func CheckQuestionsStillMatch(before, after []QuestionnaireQuestion) error {
	next := make(map[string]QuestionnaireQuestion, len(after))
	for _, q := range after {
		next[q.ID] = q
	}
	for i, old := range before {
		q, ok := next[old.ID]
		if !ok {
			return fmt.Errorf("pertanyaan nomor %d sudah dijawab peserta dan tidak bisa dihapus", i+1)
		}
		if q.Type != old.Type {
			return fmt.Errorf("tipe pertanyaan nomor %d sudah dijawab peserta dan tidak bisa diganti", i+1)
		}
		for _, opt := range old.Options {
			if !slices.Contains(q.Options, opt) {
				return fmt.Errorf("opsi pertanyaan nomor %d sudah dipakai peserta dan tidak bisa dihapus atau diganti", i+1)
			}
		}
		if q.Type == QuestionScale && q.ScaleMax < old.ScaleMax {
			return fmt.Errorf("skala pertanyaan nomor %d tidak bisa diperkecil setelah ada jawaban", i+1)
		}
	}
	return nil
}

// PublicQuestions removes the answer key and grading guide.
func PublicQuestions(qs []QuestionnaireQuestion) []QuestionnaireQuestion {
	out := make([]QuestionnaireQuestion, len(qs))
	copy(out, qs)
	for i := range out {
		out[i].Correct, out[i].Rubric = nil, ""
	}
	return out
}
