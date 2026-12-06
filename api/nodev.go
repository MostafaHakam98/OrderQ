//go:build !dev

package api

import "context"

// DevBuild says whether this binary has the testing commands
// (Config.DevImpersonate). This one doesn't: they are left out of deployed builds.
const DevBuild = false

func (svc *Service) devCommand(context.Context, *Message) bool { return false }

func isDevAccount(string) bool { return false }
