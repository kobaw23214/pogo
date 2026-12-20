package session

// TurnReview is the immutable comparison for the run that began with a user
// message. The shadow refs and blob identities stay server-side.
type TurnReview struct {
	Folder    string       `json:"folder,omitempty"`
	Run       string       `json:"run"`
	Before    string       `json:"before"`
	After     string       `json:"after"`
	Files     []ReviewFile `json:"files"`
	Truncated bool         `json:"truncated,omitempty"`
}

type ReviewFile struct {
	NewBytes int64  `json:"newBytes,omitempty"`
	Path     string `json:"path"`
	Status   string `json:"status"`
	Added    int    `json:"added"`
	Removed  int    `json:"removed"`
	Source   string `json:"source"`
	CanUndo  bool   `json:"canUndo"`
	OldBlob  string `json:"oldBlob"`
	NewBlob  string `json:"newBlob"`
	OldMode  string `json:"oldMode"`
	NewMode  string `json:"newMode"`
}

func (s *Store) AppendTurnReview(review TurnReview) error {
	return s.append(Record{Type: "turn_review", TurnReview: &review})
}

// The active branch is the authority, including after a fork. Legacy sessions
// have no records and do not acquire invented historical differences.
func (s *Store) TurnReviews() map[string]*TurnReview {
	out := map[string]*TurnReview{}
	for _, rec := range s.chain("") {
		if rec.Type == "turn_review" && rec.TurnReview != nil {
			out[rec.TurnReview.Run] = rec.TurnReview
		}
	}
	return out
}
