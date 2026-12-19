---
displayName: WoW addon update
enabled: false
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "0 9 * * *"
x-homelab:
  priority: 5
---
Re-pin the outdated WoW Forever addons in `modules/desktop/wow/addons.json`
with `nix run .#update-wow-addons`, and make everything build again.
