package mark

// Went is how far a task, or a part of one, has come.
type Went int

const (
	Going   Went = iota // A process works at it.
	Done                // It went well.
	Failed              // It did not.
	Stopped             // Somebody stopped it.
	Cut                 // Its process ended in the middle, and nobody knows more.
)

// String is the word that programs are given.
func (w Went) String() string {
	return [...]string{"running", "done", "failed", "stopped", "cut-off"}[w]
}

// OfTask returns its sign, as Of does for a node.
func OfTask(w Went, ascii bool) string {
	if ascii {
		return [...]string{"+", "#", "!", "-", "!"}[w]
	}
	return [...]string{"◐", "■", "▲", "□", "▲"}[w]
}
