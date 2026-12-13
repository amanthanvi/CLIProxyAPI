//go:build !linux

package cliproxy

import "context"

func (s *Service) serveHandoff(context.Context, context.CancelFunc) (func(), error) {
	return func() {}, nil
}
