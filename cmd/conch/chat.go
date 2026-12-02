package main

import "github.com/Amitgb14/conch/internal/chat"

// runChat is `conch chat`: the host a Chat session's pane runs (#428).
func runChat(args []string) error { return chat.Main(args) }
