//go:build !windows

package powernotify

func RegisterSessionEndNotifications(func()) (func(), error) {
	return func() {}, nil
}

func RegisterSessionEndNotificationsWithReason(func(SessionEndReason)) (func(), error) {
	return func() {}, nil
}
