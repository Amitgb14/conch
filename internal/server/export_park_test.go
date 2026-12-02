package server

import "time"

// SetParkTiming makes servers started after it look for agents to park
// every tick, count park_after in units of minute, wait look before an
// opened pane wakes its agent and ready for a woken agent to be ready;
// it gives back a restore to run once those servers have stopped.
func SetParkTiming(tick, minute, look, ready time.Duration) (restore func()) {
	oldTick, oldMinute, oldLook, oldReady, oldPoll := parkTick, parkMinute, wakeLookDelay, wakeReadyWait, wakePoll
	parkTick, parkMinute, wakeLookDelay, wakeReadyWait, wakePoll = tick, minute, look, ready, 50*time.Millisecond
	return func() {
		parkTick, parkMinute, wakeLookDelay, wakeReadyWait, wakePoll = oldTick, oldMinute, oldLook, oldReady, oldPoll
	}
}
