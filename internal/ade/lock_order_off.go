//go:build !lockcheck

package ade

// Without the lockcheck tag the order is not checked and these compile to
// nothing.

func lockOrderWait[P lockPlace](any)               {}
func lockOrderTook[P lockPlace](any)               {}
func lockOrderLeft[P lockPlace](any)               {}
func lockOrderLeftBy[P lockPlace](any, lockHolder) {}
func lockOrderHolder() lockHolder                  { return 0 }
