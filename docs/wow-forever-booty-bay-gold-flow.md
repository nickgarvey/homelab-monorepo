# Booty Bay (house 116): gold flow and who buys

Research on what sells on Blackwater (116) and why, measured on 116 from
2026-11-29 05:26 to 12-04 01:04 UTC (110 hourly snapshots), before the raids
that open on 2026-12-09; sales are counted as in
[wow-forever-auction-house.md](wow-forever-auction-house.md), "How sales were
counted".

## Gold per day on 116

About **30–34k g a day** changes hands; the 15% cut removes about 4.5–5k of it.
Day-to-day totals were flat across the window.

| Category | g/day | What drives it |
|---|---|---|
| Gear (armor, weapons) | 6.5–8k (~2,200 items) | Levelling upgrades at 30–49; median sale 99s; sales of 50g+ are 1% of items and about 1–2k g of the gold |
| Misc: quest items, pets, gems, bags, ammo, dyes | 3.5–4k | Quest turn-ins near Gadgetzan/Stranglethorn, Blasted Lands buffs, Cenarion Circle rep; whelplings ~140g |
| Metal & Stone | 2.4–2.8k | Blacksmithing/Engineering skill-ups; Arcanite (8–15 bars a day, transmute-capped) |
| Alchemy consumables and Consumable Other | ~2.7k | Levelling potions; Waylaid Crates, camp objects and writ orders (~0.7–1.8k of it) |
| Herbs | 2.2–2.6k, rising | ~10 alchemists levelling a day; raid herbs climbing (Black Lotus 12 → 17g) |
| Recipes | 2.0–2.5k (600–750 a day) | 57% endgame drops (flasks, Crusader, epic plans), 32% new Forever drops |
| Leather | 1.9–2.5k | Salt and Cured Rugged Hide nearly half; hide ≈ salt ÷ 2 + the cut |
| Food & cooking | 2.0–2.2k | Well Fed's +5% XP: levellers at 25–44; neutral-town cooking quests |
| Engineering (parts, explosives, devices) | 2.0–2.2k | Delicate Arcanite Converter ~22 a day at 45–48g (40–47%); skill-up parts |
| Enchanting (mats, armor kits) | 1.9–2.3k | Greater Eternal Essence a third; ~5 enchanters levelling and 15–30 major enchants a day |
| Elemental | 0.7–1.0k | Craft reagents; much of the rest is reset sweeps; Essence of Water the clean market |
| Cloth | 0.75–0.85k | First Aid and Tailoring levelling; prices pinned at vendor ÷ 0.85 |

## Who comes to 116, and why

116 does about 15–20% of the Alliance house's (110) trade in most categories
and roughly 7–10% of 110 and 113 (presumed the paired Horde house: the
collector numbers houses in blocks of three, Alliance 110–112, Horde 113–115,
Blackwater 116–118) together. Its buyers pay for convenience: 116 prices run a
median 1.3–1.8× 110's, and the ratio falls with value (engineering: 1.27× at
1g+, 2.3× under 5s), because carries close the gap on dear goods.

- **Location sets the share.** Blackwater serves Booty Bay, Gadgetzan and
  Everlook. Gear for levels 30–49 (Stranglethorn, Tanaris) sells 31–36% as
  much on 116 as on 110, against 14–19% below 30 and 4% at 60. Quest goods for
  quests in Gadgetzan and Booty Bay outsell 110 (Wastewander Water Pouch 452
  against 147 a day; Alterac Swiss 676 against 289 for the Gadgetzan cooking
  quest). Leathers skinned near Gadgetzan and metal (the house nearest
  Winterspring and Mount Hyjal) reach 25–40%.
- **Raid and PvP consumables stay on the faction houses.** Flasks, Mongoose,
  Greater Protection potions and explosives sell 0–2% as much on 116 (Goblin
  Sapper Charge 102 / 99 / 1.5 g a day on 110 / 113 / 116). Alchemy's 116
  share falls from 13–15% below level 40 to 0.7% at 50+.
- **Faction-only demand stays home:** Tough Condor Meat 17 a day on 116
  against 123 on 110; Favor for Krazek is Alliance-only.
- **116 can lead where both factions dump goods:** Waylaid Crates (47% of
  110's gold), pets (47%), Wool (Horde's house is dearer).

## Demand model

Units of an item a day on 116 ≈ Σ over its uses of (characters doing that use
a day) × (units per use) × (share bought rather than farmed) × (116's share).
The uses that explain most of the flow:

- **Levelling**: gear, Well Fed food (about 4 an hour while levelling), potions,
  quest items. Scales with player-hours in each level band; 116's share peaks
  for levels 25–49.
- **Profession skill-ups**: herbs, cloth, leather, bars, dust, parts and cheap
  recipes. Fits at 116: ~10 alchemists, ~5 enchanters, 6–8 leatherworkers at
  150–200, ~5 Thorium-bracket blacksmiths a day.
- **Endgame crafts**: Arcanite, Greater Eternal Essence, Cured Rugged Hide,
  Delicate Arcanite Converter, endgame recipes. Capped by cooldowns
  (transmutes, Salt Shaker 71h, Mooncloth).
- **Forever systems**: writ orders (about 1g each on every house), Waylaid
  Crates, camp objects, cloth-donation factions.

Price ≈ max(vendor sell ÷ 0.85, the faction-house price ÷ 0.85 + a carry
premium), capped by any vendor near the house (Black Lotus 50g at the
Riverglades Black Market).

## What should change

- Raids from 2026-12-09: Arcanite, Heavy Thorium, Fel Leather, Pristine
  Scale, Cured Rugged Hide, Greater Eternal Essence, raid herbs and level 45+
  food up; Nexus Crystal down as raid epics are disenchanted. Raid consumables
  mostly on the faction houses.
- The population levelling past the 20s (median character level 22 at the
  start) moves gear demand on 116 through the 30s and 40s, then to the faction
  houses at 60. Low-tier mats and levelling food fade.
- Re-measure after the raids open and with weeks of data (weekday cycle).

## What our methods cover

Measured on 2026-12-04 over 2026-11-29 08:00 to 12-04 02:04 UTC. Of 116's
sales by gold:

| Kind | g/day on 116 | Method |
|---|---|---|
| Gear (with the gear ids Battle.net has no record of) | ~10.5k | gear (`wow-trade gear`) |
| Commodities whose 116 median floor × 0.85 beats 110's by 1.5s+, with fills in 4+ hours | ~13.9k | carry (`wow-trade carry`) |
| Commodities without that gap, raw (herbs, cloth, leather, cooking meat) | ~9.3k | none |
| Commodities without that gap, crafted (bars, cured hide, bolts, transmutes) | ~6.8k | none (no crafting professions) |
| Recipes, pets, bags | ~3.5k (110: ~20k) | recipes (`wow-trade recipes`) |
