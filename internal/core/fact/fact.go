// Package fact holds what is known about something, including that it is not
// known.
//
// A command that failed and a command that answered "nothing" lead to opposite
// decisions: a node with no jobs may be restarted, a node whose jobs could not
// be counted may not. Of keeps the two apart, so that a caller has to say what
// it does with each.
package fact

import "errors"

// ErrNotAsked is why a zero Of is unknown.
var ErrNotAsked = errors.New("not asked yet")

type state int

const (
	unknown state = iota // The zero value, so that a forgotten field is not taken for an answer.
	none
	some
)

// Of is a value of type T, or the answer that there is none, or not known.
type Of[T any] struct {
	state state
	value T
	err   error
}

// Some is a known value.
func Some[T any](v T) Of[T] { return Of[T]{state: some, value: v} }

// None is the answer that there is no value.
func None[T any]() Of[T] { return Of[T]{state: none} }

// Unknown is a question that got no answer, and why.
func Unknown[T any](why error) Of[T] {
	if why == nil {
		why = ErrNotAsked
	}
	return Of[T]{err: why}
}

// Get returns the value. ok is false when there is none and when it is not known.
func (o Of[T]) Get() (v T, ok bool) { return o.value, o.state == some }

// Known reports whether the question was answered, with a value or with none.
func (o Of[T]) Known() bool { return o.state != unknown }

// Has reports whether there is a value and it is known.
func Has[T any](o Of[T]) bool { return o.state == some }

// IsNone reports whether the answer was that there is no value.
func (o Of[T]) IsNone() bool { return o.state == none }

// Why returns the reason a value is not known, and nil when it is known.
func (o Of[T]) Why() error {
	switch {
	case o.state != unknown:
		return nil
	case o.err == nil:
		return ErrNotAsked
	}
	return o.err
}

// Is reports whether the value is known and equal to v. For a value that is not
// known it is false, and so is IsNot.
func Is[T comparable](o Of[T], v T) bool { return o.state == some && o.value == v }

// IsNot reports whether it is known that the value is not v.
func IsNot[T comparable](o Of[T], v T) bool {
	return o.state == none || (o.state == some && o.value != v)
}
