// Only in the isolated test workspace. Replace Docker discovery, not proof or source verification.
package channel

import "github.com/hansonyu183/zagent/adapters/freehand/firstsend"

func TestEntry[M any, R receipt](r *firstsend.Receiver) Entry[M, R] { return entry[M, R]{r} }
