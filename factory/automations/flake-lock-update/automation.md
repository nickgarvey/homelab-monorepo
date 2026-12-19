---
displayName: Flake lock update
enabled: false
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "0 10 * * *"
x-homelab:
  priority: 5
---
Update every input in `flake.lock` (`nix flake update`) and make everything
build again.
