// Package ade is ez-code's Daemon and Gateway.
//
// The Daemon owns the registry of Projects and Workspaces, the Native
// Providers it starts and stops, their sessions and runs, terminals,
// schedules and A2UI Surfaces. The Gateway serves the web app and carries
// the browser's requests to the Daemon over the IPC contract.
package ade
