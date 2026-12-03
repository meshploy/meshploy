//go:build !linux

package main

// addToLauncher is Linux's: elsewhere the app is installed as an app bundle
// or by an installer, which lists it.
func addToLauncher() (bool, error) { return false, nil }
