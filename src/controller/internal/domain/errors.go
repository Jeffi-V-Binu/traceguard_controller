package domain

import "errors"

var (
	// ErrNotFound indicates a requested block, event, or policy does not exist.
	ErrNotFound = errors.New("not found")

	// ErrInvalidInput indicates malformed trap context, block data, or policy parameters.
	ErrInvalidInput = errors.New("invalid input")

	// ErrConflict indicates a duplicate resource ID where overwrite was not requested.
	ErrConflict = errors.New("conflict")

	// ErrStoreFull indicates a bounded buffer or store capacity limit rejected a write.
	ErrStoreFull = errors.New("store full")
)
