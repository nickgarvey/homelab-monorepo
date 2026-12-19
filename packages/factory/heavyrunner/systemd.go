package heavyrunner

import "context"

// SystemdVM boots the VM by starting Unit (factory-heavy-vm.service, a
// oneshot running Host): `systemctl start` returns when the boot has ended.
type SystemdVM struct {
	Run       Commands
	Systemctl string
	Unit      string
}

func (s SystemdVM) Boot(ctx context.Context) error {
	_, err := s.Run.Run(ctx, Cmd{Name: s.Systemctl, Args: []string{"start", s.Unit}})
	return err
}

func (s SystemdVM) Stop(ctx context.Context) error {
	_, err := s.Run.Run(ctx, Cmd{Name: s.Systemctl, Args: []string{"stop", s.Unit}})
	return err
}
