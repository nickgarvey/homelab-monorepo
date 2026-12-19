---
displayName: Main build
enabled: false
worker: main-builder
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "*/15 * * * *"
x-homelab:
  priority: 5
---
Build main's head and push it to the homelab binary cache.
