package powernotify

// SessionEndReason distinguishes OS shutdown/reboot from user logoff on WM_ENDSESSION.
type SessionEndReason string

const (
	SessionEndReasonShutdown SessionEndReason = "shutdown"
	SessionEndReasonLogoff   SessionEndReason = "logoff"
)
