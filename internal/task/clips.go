package task

// Clip is text an agent left on its task for Ben to copy into something on
// his laptop, such as a Slack message.
type Clip struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// ClipChange is one clip event: set adds the clip or replaces the text of the
// one with its label, and the other kind removes it.
type ClipChange struct {
	Set   bool
	Label string
	Text  string
}

// FoldClips folds the task's clip events, oldest first, into its clips in
// the order they were first added. New text keeps the clip's place; a clip
// removed and added again goes to the end.
func FoldClips(changes []ClipChange) []Clip {
	clips := []Clip{}
	for _, c := range changes {
		i := -1
		for j, cl := range clips {
			if cl.Label == c.Label {
				i = j
				break
			}
		}
		switch {
		case c.Set && i >= 0:
			clips[i].Text = c.Text
		case c.Set:
			clips = append(clips, Clip{Label: c.Label, Text: c.Text})
		case i >= 0:
			clips = append(clips[:i], clips[i+1:]...)
		}
	}
	return clips
}
