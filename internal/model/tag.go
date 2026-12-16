package model

// TagState is the decision taken on a suggested tag.
type TagState string

// Tag states. TagPending means "suggested by the LLM, no decision yet"
// and is never stored in the tags table.
const (
	TagPending  TagState = ""
	TagAccepted TagState = "accepted"
	TagRejected TagState = "rejected"
)

// Tag is an entry of the tag dictionary.
type Tag struct {
	Name    string
	State   TagState
	AliasOf string // non-empty if the tag was merged into another one
}

// TagSuggestion is a suggested tag with its frequency (view T).
type TagSuggestion struct {
	Tag     string
	Count   int // number of papers the tag was suggested for
	State   TagState
	AliasOf string
}
