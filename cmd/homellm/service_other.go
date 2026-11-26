//go:build !darwin && !linux && !windows

package main

import "errors"

// No service manager integration on other systems: run homellm with -config under whatever
// supervisor the system has.
type noService struct{}

func newService() service { return noService{} }

var errNoService = errors.New("homellm service isn't supported on this OS; run `homellm -config <file>` under your own supervisor")

func (noService) install(string, []string, string) error { return errNoService }
func (noService) uninstall() error                       { return errNoService }
func (noService) start() error                           { return errNoService }
func (noService) stop() error                            { return errNoService }
func (noService) status() (string, error)                { return "", errNoService }
