# System troubleshooting

- Temperatures empty: no hwmon/thermal sensors exposed (common in VMs); report as unavailable.
- Battery unavailable: desktop machine or no `/sys/class/power_supply/BAT*`.
- CPU usage 0 on first call: utilisation needs two samples; call again or use `pc sys metrics`.
- `pc doctor` checks installation, socket, systemd units and the graphical environment.
