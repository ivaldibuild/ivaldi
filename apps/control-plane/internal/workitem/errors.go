package workitem

import "errors"

var (
	ErrInvalid  = errors.New("invalid input")
	ErrArchived = errors.New("archived")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("work item conflict")
)
