package domain

import "slices"

// ApplicationStatus is the one status a participant has in a batch. The batch phase
// (schedules) and the skill level (LevelResult) are separate things.
type ApplicationStatus string

const (
	StatusRegistered ApplicationStatus = "registered"
	StatusInvited    ApplicationStatus = "invited"
	StatusWaitlisted ApplicationStatus = "waitlisted"
	StatusAccepted   ApplicationStatus = "accepted"
	StatusProject    ApplicationStatus = "project"
	StatusListener   ApplicationStatus = "listener"
	StatusGraduated  ApplicationStatus = "graduated"
	StatusAlumni     ApplicationStatus = "alumni"
	StatusRejected   ApplicationStatus = "rejected"
	StatusWithdrawn  ApplicationStatus = "withdrawn"
)

// ApplicationStatuses lists every status in program order.
var ApplicationStatuses = []ApplicationStatus{
	StatusRegistered, StatusInvited, StatusWaitlisted, StatusAccepted, StatusProject,
	StatusListener, StatusGraduated, StatusAlumni, StatusRejected, StatusWithdrawn,
}

var statusLabels = map[ApplicationStatus]string{
	StatusRegistered: "Terdaftar",
	StatusInvited:    "Ikut Seleksi",
	StatusWaitlisted: "Cadangan",
	StatusAccepted:   "Diterima",
	StatusProject:    "Tim Proyek",
	StatusListener:   "Pendengar",
	StatusGraduated:  "Lulus",
	StatusAlumni:     "Alumni",
	StatusRejected:   "Belum Diterima",
	StatusWithdrawn:  "Mengundurkan Diri",
}

func (s ApplicationStatus) Valid() bool { return slices.Contains(ApplicationStatuses, s) }

func (s ApplicationStatus) LabelID() string {
	if label, ok := statusLabels[s]; ok {
		return label
	}
	return string(s)
}

// HoldsSeat reports whether the status counts against the batch capacity.
func (s ApplicationStatus) HoldsSeat() bool {
	return s == StatusAccepted || s == StatusProject || s == StatusListener
}

// SeatStatuses lists the statuses that occupy a seat.
func SeatStatuses() []string { return statusesWhere(ApplicationStatus.HoldsSeat) }

func statusesWhere(keep func(ApplicationStatus) bool) []string {
	var out []string
	for _, s := range ApplicationStatuses {
		if keep(s) {
			out = append(out, string(s))
		}
	}
	return out
}

// LevelResult is the skill level reached at the final assessment.
type LevelResult string

const (
	LevelNone LevelResult = ""
	LevelL1   LevelResult = "L1"
	LevelL2   LevelResult = "L2"
)

var levelLabels = map[LevelResult]string{LevelL1: "L1 Asisten", LevelL2: "L2 Pelaksana"}

// StatusOption is one complete choice an admin can make for a participant.
type StatusOption struct {
	Status ApplicationStatus
	Level  LevelResult
}

func (o StatusOption) LabelID() string {
	if label, ok := levelLabels[o.Level]; ok {
		return o.Status.LabelID() + " " + label
	}
	return o.Status.LabelID()
}

var statusTransitions = map[ApplicationStatus][]StatusOption{
	StatusRegistered: {{Status: StatusInvited}, {Status: StatusRejected}, {Status: StatusWithdrawn}},
	StatusInvited:    {{Status: StatusAccepted}, {Status: StatusWaitlisted}, {Status: StatusRejected}, {Status: StatusWithdrawn}},
	StatusWaitlisted: {{Status: StatusAccepted}, {Status: StatusRejected}, {Status: StatusWithdrawn}},
	StatusAccepted:   {{Status: StatusProject}, {Status: StatusListener}, {Status: StatusWithdrawn}},
	StatusProject: {
		{Status: StatusGraduated, Level: LevelL1}, {Status: StatusGraduated, Level: LevelL2},
		{Status: StatusAlumni}, {Status: StatusWithdrawn},
	},
	StatusListener: {{Status: StatusAlumni}, {Status: StatusWithdrawn}},
}

// defaultPrevious is used for rows without a recorded previous status: data from before
// the column existed, and people who were just moved back by a correction.
var defaultPrevious = map[ApplicationStatus]ApplicationStatus{
	StatusInvited:    StatusRegistered,
	StatusWaitlisted: StatusInvited,
	StatusAccepted:   StatusInvited,
	StatusProject:    StatusAccepted,
	StatusListener:   StatusAccepted,
	StatusGraduated:  StatusProject,
	StatusAlumni:     StatusProject,
	StatusRejected:   StatusInvited,
	StatusWithdrawn:  StatusRegistered,
}

// NextOptions lists the regular next steps from this status.
func (s ApplicationStatus) NextOptions() []StatusOption {
	return slices.Clone(statusTransitions[s])
}

// StatusLabel is the label shown everywhere, including the level for graduates.
func (a Application) StatusLabel() string {
	return StatusOption{Status: a.Status, Level: a.Level}.LabelID()
}

// PreviousStatus returns the status the last decision was made from ("" for registered).
func (a Application) PreviousStatus() ApplicationStatus {
	if a.Previous.Valid() && slices.ContainsFunc(statusTransitions[a.Previous], func(o StatusOption) bool { return o.Status == a.Status }) {
		return a.Previous
	}
	return defaultPrevious[a.Status]
}

// CorrectionOptions lists the ways to undo a misclick: back to the previous status first,
// then the other outcomes of that same decision.
func (a Application) CorrectionOptions() []StatusOption {
	prev := a.PreviousStatus()
	if prev == "" {
		return nil
	}
	out := []StatusOption{{Status: prev}}
	for _, o := range statusTransitions[prev] {
		if o.Status != a.Status || o.Level != a.Level {
			out = append(out, o)
		}
	}
	return out
}

// PreviousAfter returns the previous status to store once the option is applied.
func (a Application) PreviousAfter(o StatusOption, correction bool) ApplicationStatus {
	if !correction {
		return a.Status
	}
	if prev := a.PreviousStatus(); o.Status != prev {
		return prev
	}
	return ""
}

// ProgramPhase is the part of the program a task or material belongs to.
type ProgramPhase string

const (
	PhaseSelection ProgramPhase = "selection"
	PhaseClass     ProgramPhase = "class"
	PhaseProject   ProgramPhase = "project"
)

func (p ProgramPhase) Valid() bool {
	return p == PhaseSelection || p == PhaseClass || p == PhaseProject
}

type ForumAccess string

const (
	ForumOfficialOnly ForumAccess = "official"
	ForumRead         ForumAccess = "read"
	ForumWrite        ForumAccess = "write"
)

// ParticipantAccess is what a status opens in the talent portal.
type ParticipantAccess struct {
	Materials []ProgramPhase
	Tasks     []ProgramPhase
	Submit    bool
	Forum     ForumAccess
}

var (
	selectionOnly = []ProgramPhase{PhaseSelection}
	untilClass    = []ProgramPhase{PhaseSelection, PhaseClass}
	allPhases     = []ProgramPhase{PhaseSelection, PhaseClass, PhaseProject}
)

func (s ApplicationStatus) Access() ParticipantAccess {
	switch s {
	case StatusInvited:
		return ParticipantAccess{Materials: selectionOnly, Tasks: selectionOnly, Submit: true, Forum: ForumOfficialOnly}
	case StatusAccepted, StatusListener:
		return ParticipantAccess{Materials: allPhases, Tasks: untilClass, Submit: true, Forum: ForumWrite}
	case StatusProject:
		return ParticipantAccess{Materials: allPhases, Tasks: allPhases, Submit: true, Forum: ForumWrite}
	case StatusGraduated, StatusAlumni:
		return ParticipantAccess{Materials: allPhases, Tasks: allPhases, Forum: ForumRead}
	default:
		return ParticipantAccess{Forum: ForumOfficialOnly}
	}
}

func (a ParticipantAccess) CanOpenMaterial(p ProgramPhase) bool {
	return slices.Contains(a.Materials, p)
}
func (a ParticipantAccess) CanOpenTask(p ProgramPhase) bool   { return slices.Contains(a.Tasks, p) }
func (a ParticipantAccess) CanSubmitTask(p ProgramPhase) bool { return a.Submit && a.CanOpenTask(p) }

// StatusesThatSubmit lists the statuses expected to work on tasks of a phase.
func StatusesThatSubmit(p ProgramPhase) []string {
	return statusesWhere(func(s ApplicationStatus) bool { return s.Access().CanSubmitTask(p) })
}
