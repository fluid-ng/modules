// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux && !darwin

package main

// Elsewhere, no way to turn the echo off is known here: grant refuses rather than show a password.
func openTerminal() (terminal, error) { return nil, errNoTerminal }
