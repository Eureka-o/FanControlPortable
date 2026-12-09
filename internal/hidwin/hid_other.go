//go:build !windows

package hidwin

type stubProvider struct{}

func NewProvider() Provider {
	return stubProvider{}
}

func (stubProvider) Enumerate(Filter) ([]DeviceInfo, error) {
	return nil, ErrUnsupportedPlatform
}

func (stubProvider) OpenPath(string) (Device, error) {
	return nil, ErrUnsupportedPlatform
}

func Enumerate(Filter) ([]DeviceInfo, error) {
	return nil, ErrUnsupportedPlatform
}

func OpenPath(string) (Device, error) {
	return nil, ErrUnsupportedPlatform
}
