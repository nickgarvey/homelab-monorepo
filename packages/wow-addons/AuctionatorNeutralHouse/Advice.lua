-- Advice: what to do with each item the bank alt holds, from
-- AuctionatorNeutralHouse_Advice (written by `wow-trade advice --write`
-- through `nix run .#wow-addons -- advice`, hourly and after every plan),
-- with the newest bargain list (Bargains.lua) and the current buy list
-- (BuyList.lua) for items it doesn't cover yet.
-- A list line may be a probe (bought to learn whether the item sells), and
-- its tooltip says "(probe)" and its Selling-tab line starts with "PROBE",
-- both in purple.
-- Each item is "list" on a house at a price, "hold" (not this check: over
-- its post budget, so it waits in the bags or bank for a later one), or
-- "stop" (vendor where a merchant buys it, else hold).
--
-- It shows the advice four ways:
-- - a ring around the item's bag slot: blue to list on Stormwind, orange
--   for Booty Bay, grey to hold it for a later check, red to stop listing it; only on trading characters:
--   Bankalt Gur unless turned off, any other character once `/trading on`
--   (AUCTIONATOR_NEUTRAL_HOUSE_TRADING, per character);
-- - a tooltip line: "List on <house> at <price>", after an expiry "Relist on
--   <house> at ≤ <price> (step n of 3, sells at <target>)", "Hold", or "Stop
--   listing";
-- - in Auctionator's Selling tab: a line beside the item's name, the
--   advice's price in the price box for an auction at the right house (a
--   commodity keeps Auctionator's floor price), replaced once the live
--   search is in by the post-time price (the best of the advice's price and
--   1c under each other seller's copy, scored on the key's sales and the
--   copies ahead), the check interval as the duration, and for gear with a
--   random suffix how many other sellers' copies of that exact suffix the
--   live search shows (the list mixes every suffix); each auction posted
--   with a post-time price is logged (AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG) for
--   `wow-trade pricing`;
-- - a check when an auction is posted, which warns (red chat line and
--   on-screen error) on a stopped item, the wrong house, an auction relisted
--   after an expiry above the step-down price, a suffixed piece priced from
--   another suffix's copy, or a duration other than the agreed check
--   interval. A first listing is never warned about its price:
--   a high first try is the user's call. The check runs after the post
--   (C_AuctionHouse is hooked, never blocked).

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

-- The houses, as the user calls them, each in its own colour so the two
-- read apart at a glance; and the colour of "stop".
local HOUSES = {
  [110] = {name = "Stormwind", hex = "3fa9ff", rgb = {0.25, 0.66, 1.0}},
  [116] = {name = "Booty Bay", hex = "ff9a2e", rgb = {1.0, 0.6, 0.18}},
}
local STOP = {hex = "ff3333", rgb = {1.0, 0.15, 0.15}}
local HOLD = {hex = "9d9d9d", rgb = {0.55, 0.55, 0.55}}
local PROBE = {hex = "b48cff"}
-- Forever's post durations 1, 2, 3 in hours (as in Deposits.lua).
local DURATION_HOURS = {2, 8, 24}
-- The step-down's steps (wow-trade's StepDownSteps), and the slack over its
-- price before the post check warns.
local STEPS = 3
local PRICE_SLACK = 1.02

local function Money(copper)
  return GetMoneyString(math.floor(copper + 0.5), true)
end

local function Colour(hex, text)
  return "|cff" .. hex .. text .. "|r"
end

local function White(text)
  return WHITE_FONT_COLOR:WrapTextInColorCode(text)
end

-- The suffix bonus id of an item link: 0 for none, nil when it can't be told
-- (no link, or an Auctionator without Forever's suffix table).
local function SuffixOf(link)
  local ids = Auctionator.Utilities and Auctionator.Utilities.SuffixBonusIDs
  local s = type(link) == "string" and link:match("item:([%-%d:]*)")
  if type(ids) ~= "table" or not s then
    return nil
  end
  -- id, enchant, 4 gems, suffix, unique, link level, spec, upgrade type,
  -- difficulty, then the number of bonus ids and the ids.
  local f = {}
  for v in (s .. ":"):gmatch("([^:]*):") do
    f[#f + 1] = v
  end
  for i = 14, 13 + (tonumber(f[13]) or 0) do
    local b = tonumber(f[i])
    if b and ids[b] then
      return b
    end
  end
  return 0
end
ns.SuffixOf = SuffixOf

-- item id -> its advice entries, one per item key, the strongest first (as
-- wow-trade writes them). An entry's bonus lists the key's bonus ids
-- ("12749", or "" for a key without them).
local byItem = {}
local advice = AUCTIONATOR_NEUTRAL_HOUSE_ADVICE
if type(advice) == "table" and type(advice.items) == "table" then
  for _, item in ipairs(advice.items) do
    byItem[item.id] = byItem[item.id] or {}
    table.insert(byItem[item.id], item)
  end
else
  advice = nil
end
local intervalH = advice and advice.interval_h

-- The suffix bonus id among an entry's bonus ids: 0 for none.
local function EntrySuffix(entry)
  local ids = Auctionator.Utilities and Auctionator.Utilities.SuffixBonusIDs or {}
  for b in tostring(entry.bonus or ""):gmatch("%d+") do
    if ids[tonumber(b)] then
      return tonumber(b)
    end
  end
  return 0
end

-- How long a bargain list (Bargains.lua) stands in for the advice: the
-- ledger gives a buy to a list made at most 24h before it, and the hourly
-- advice covers the copy once a /reload has saved it.
local BARGAIN_ADVICE_AGE = 24 * 3600

-- The bargain table's key for an item and its suffix bonus id: "<id>", or
-- "<id>:<suffix name>" (Bargains.lua's MatchKey); nil when the suffix's name
-- can't be told.
local function BargainKey(itemID, suffix)
  if suffix == 0 then
    return tostring(itemID)
  end
  local u = Auctionator.Utilities or {}
  local index = u.SuffixBonusIDs and u.SuffixBonusIDs[suffix]
  local name = index and u.SuffixLabels and u.SuffixLabels[index]
  return name and (itemID .. ":" .. name) or nil
end

-- The newest bargain list line (AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS, which a
-- scan fills at once, with no /reload) for an item and its suffix, made in
-- the last BARGAIN_ADVICE_AGE, as an advice entry: list on its sell house at
-- its list price. With the suffix unknown (nil), any line of the item.
local function BargainEntry(itemID, suffix)
  local store = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS
  if type(store) ~= "table" or type(store.lists) ~= "table" then
    return nil
  end
  local key = false -- any line of the item
  if suffix ~= nil then
    key = BargainKey(itemID, suffix)
    if key == nil then
      return nil
    end
  end
  local now = time()
  local best, bestAt
  for _, l in ipairs(store.lists) do
    local at = type(l.created) == "number" and l.created or 0
    if now - at < BARGAIN_ADVICE_AGE and (bestAt == nil or at > bestAt) and type(l.items) == "table" then
      for _, it in ipairs(l.items) do
        if it.id == itemID and (key == false or it.key == key) and HOUSES[it.sell or 0] then
          best, bestAt = it, at
          break
        end
      end
    end
  end
  if best == nil then
    return nil
  end
  return {id = itemID, name = best.name, action = "list", house = best.sell, price = best.list or 0,
    expiries = 0, target = 0}
end

-- The advice for an item (and its suffix bonus id, when known: two suffixes
-- of one item sell at very different prices), else the newest bargain list's
-- line for that suffix, else what the buy list says, else nil. An entry of
-- the item's suffix wins, then one without bonus ids; with the suffix
-- unknown (nil), the strongest. A known suffix never takes another suffix's
-- entry.
local function Entry(itemID, suffix)
  if itemID == nil then
    return nil
  end
  local entries = byItem[itemID]
  if entries then
    if suffix ~= nil then
      for _, e in ipairs(entries) do
        if EntrySuffix(e) == suffix then
          return e
        end
      end
    end
    for _, e in ipairs(entries) do
      if (e.bonus or "") == "" then
        return e
      end
    end
    if suffix == nil then
      return entries[1]
    end
  end
  local bargain = BargainEntry(itemID, suffix)
  if bargain then
    return bargain
  end
  local listed = ns.buyList and ns.buyList[itemID]
  if listed and HOUSES[listed.house or 0] then
    return {id = itemID, name = listed.name, action = "list", house = listed.house,
      price = listed.list or 0, expiries = 0, target = 0}
  end
  return nil
end
ns.AdviceEntry = Entry -- for MailOpen.lua

-- The ring colour for an entry, or nil.
local function RingColour(entry)
  if entry == nil then
    return nil
  end
  if entry.action == "stop" then
    return STOP.rgb
  end
  if entry.action == "hold" then
    return HOLD.rgb
  end
  local house = HOUSES[entry.house or 0]
  return house and house.rgb
end

-- Tooltip lines for an entry: {left, right} pairs, or nil. Pieces are
-- coloured one at a time: colour codes don't nest. noProbe leaves the probe
-- mark out, for a caller that shows its own.
local function TipLines(entry, noProbe)
  if entry == nil then
    return nil
  end
  if entry.action == "stop" then
    local text = (entry.vendor or 0) > 0 and ("vendor " .. Money(entry.vendor) .. " each, or hold") or "hold"
    return {{Colour(STOP.hex, "Stop listing"), White(text)}}
  end
  if entry.action == "hold" then
    return {{Colour(HOLD.hex, "Hold"), White("over this check's posts; list it at a later check")}}
  end
  local house = HOUSES[entry.house or 0]
  if house == nil then
    return nil
  end
  local name = Colour(house.hex, house.name)
  local price = entry.price or 0
  -- A probe (bought to learn whether it sells) says so: the stop rules
  -- don't apply to it yet.
  local probe = entry.probe and not noProbe and Colour(PROBE.hex, " (probe)") or ""
  if (entry.expiries or 0) > 0 and price > 0 then
    local step = math.min(entry.expiries, STEPS)
    local detail = "step " .. step .. " of " .. STEPS
    if (entry.target or 0) > 0 then
      detail = detail .. ", sells at " .. Money(entry.target)
    end
    return {{"Relist on", name .. White(" at ≤ " .. Money(price) .. " (" .. detail .. ")") .. probe}}
  end
  if price > 0 then
    return {{"List on", name .. White(" at " .. Money(price)) .. probe}}
  end
  return {{"List on", name .. probe}}
end

local function HookTooltip()
  local tip = Auctionator.Tooltip
  if not (tip and tip.ShowTipWithPricingDBKey) then
    return
  end
  local showTip = tip.ShowTipWithPricingDBKey
  tip.ShowTipWithPricingDBKey = function(tooltipFrame, dbKeys, itemLink, ...)
    showTip(tooltipFrame, dbKeys, itemLink, ...)
    local lines = itemLink and TipLines(Entry(C_Item.GetItemInfoInstant(itemLink), SuffixOf(itemLink)))
    for _, line in ipairs(lines or {}) do
      tooltipFrame:AddDoubleLine(line[1], line[2])
    end
  end
end

-- Bag rings. The bags are the game's own (no bag addon is installed): the
-- ContainerFrameN windows, whose item buttons are ContainerFrameNItemM (or,
-- in clients with combined bags, enumerated by the frame). Rings are redrawn
-- when a bag opens, when the game redraws a bag, and when bag contents
-- change. Every copy of an item gets its ring.
local GetItemID = (C_Container and C_Container.GetContainerItemID) or GetContainerItemID

-- The item link in a bag slot, for its suffix; nil when the API has none.
local function SlotLink(bag, slot)
  local info = C_Container and C_Container.GetContainerItemInfo and C_Container.GetContainerItemInfo(bag, slot)
  return info and info.hyperlink
end

local function ContainerFrames()
  local frames = {}
  for i = 1, NUM_CONTAINER_FRAMES or 13 do
    local frame = _G["ContainerFrame" .. i]
    if frame then
      table.insert(frames, frame)
    end
  end
  if ContainerFrameCombinedBags then
    table.insert(frames, ContainerFrameCombinedBags)
  end
  return frames
end

local function ItemButtons(frame)
  local buttons = {}
  if frame.EnumerateValidItems then
    for _, button in frame:EnumerateValidItems() do
      table.insert(buttons, button)
    end
    return buttons
  end
  local name = frame:GetName()
  for i = 1, frame.size or 0 do
    local button = name and _G[name .. "Item" .. i]
    if button then
      table.insert(buttons, button)
    end
  end
  return buttons
end

-- The ring is the action-button border texture, blended additively, the
-- usual way addons draw a coloured glow around a slot.
local function SetRing(button, rgb)
  local ring = button.neutralHouseRing
  if rgb == nil then
    if ring then
      ring:Hide()
    end
    return
  end
  if ring == nil then
    ring = button:CreateTexture(nil, "OVERLAY")
    ring:SetTexture("Interface\\Buttons\\UI-ActionButton-Border")
    ring:SetBlendMode("ADD")
    ring:SetPoint("CENTER")
    local size = button:GetWidth()
    if not size or size <= 0 then
      size = 37
    end
    ring:SetSize(size * 1.85, size * 1.85)
    button.neutralHouseRing = ring
  end
  ring:SetVertexColor(rgb[1], rgb[2], rgb[3])
  ring:Show()
end

-- The character trading by default: the bank alt, as GetUnitName("player")
-- gives it with spaces or dashes as one dash (Holdings.lua's FullName).
local DEFAULT_TRADER = "Bankalt-Gur"

local function IsDefaultTrader()
  local full = GetUnitName and GetUnitName("player")
  return type(full) == "string" and full:gsub("[%s%-]+", "-") == DEFAULT_TRADER
end

-- Whether this character shows the rings: its /trading setting, else true
-- only for the bank alt. Saved variables load after this file runs, so it is
-- read each time the bags are drawn.
local function Trading()
  local set = AUCTIONATOR_NEUTRAL_HOUSE_TRADING
  if type(set) == "boolean" then
    return set
  end
  return IsDefaultTrader()
end

local function UpdateBag(frame)
  if not (frame and frame:IsShown()) then
    return
  end
  local trading = Trading()
  for _, button in ipairs(ItemButtons(frame)) do
    local bag = button.GetBagID and button:GetBagID() or frame:GetID()
    local slot = button:GetID()
    SetRing(button, trading and RingColour(Entry(GetItemID(bag, slot), SuffixOf(SlotLink(bag, slot)))) or nil)
  end
end

local function UpdateBags()
  for _, frame in ipairs(ContainerFrames()) do
    UpdateBag(frame)
  end
end

local function HookBags()
  if GetItemID == nil then
    return
  end
  for _, frame in ipairs(ContainerFrames()) do
    frame:HookScript("OnShow", UpdateBag)
  end
  if type(ContainerFrame_Update) == "function" then
    hooksecurefunc("ContainerFrame_Update", UpdateBag)
  end
  local events = CreateFrame("Frame")
  events:RegisterEvent("BAG_UPDATE_DELAYED")
  events:SetScript("OnEvent", UpdateBags)
end

-- /trading on | off: show or hide the bag rings on this character; with no
-- argument, say whether they are on.
local function TradingCommand(arg)
  arg = (arg or ""):lower():match("^%s*(.-)%s*$")
  if arg == "on" or arg == "off" then
    AUCTIONATOR_NEUTRAL_HOUSE_TRADING = arg == "on"
    UpdateBags()
  elseif arg ~= "" then
    Auctionator.Utilities.Message("Neutral House: /trading on | off")
    return
  end
  local why = type(AUCTIONATOR_NEUTRAL_HOUSE_TRADING) == "boolean" and "set by /trading"
    or (IsDefaultTrader() and "the bank alt, by default" or "by default")
  Auctionator.Utilities.Message(string.format("Neutral House: bag rings %s for this character (%s)",
    Trading() and "on" or "off", why))
end

local function HookCommand()
  SLASH_AUCTIONATORNEUTRALHOUSETRADING1 = "/trading"
  SlashCmdList.AUCTIONATORNEUTRALHOUSETRADING = TradingCommand
end

-- The post check. The house is the open auctioneer's: Blackwater's
-- auctioneers are neither Alliance nor Horde (as NeutralHouse.lua tells).
local currentHouse

local function Warn(text)
  Auctionator.Utilities.Message("Neutral House: " .. Colour(STOP.hex, text))
  if UIErrorsFrame then
    UIErrorsFrame:AddMessage(text, 1.0, 0.15, 0.15)
  end
end

-- Random suffixes. Auctionator's Selling tab lists every copy of a base
-- item, whatever its suffix, so a suffixed piece can look far over or under
-- the market when the copies shown are other suffixes (2026-12-07: Cobalt
-- Ring of the Monkey advised at 2g, 43 copies from 35s, none of the Monkey).
-- In Forever a suffix is a bonus id in the item link
-- (Auctionator.Utilities.SuffixBonusIDs).


-- The latest live search per item and suffix ("<id>:<bonus id>"):
-- {same, sameMin, other, otherMin}, other sellers' copies only.
local suffixSearches = {}

local function SuffixKey(itemID, suffix)
  return tostring(itemID) .. ":" .. tostring(suffix)
end

-- Counts the search results of the selling item's suffix and of the others;
-- nil for an item without suffixes on either side.
local function SuffixSummary(itemKey, link)
  local ah = C_AuctionHouse
  local mine = SuffixOf(link)
  if mine == nil or itemKey == nil or not (ah and ah.GetNumItemSearchResults and ah.GetItemSearchResultInfo) then
    return nil
  end
  local s = {same = 0, other = 0}
  local suffixed = mine ~= 0
  for i = 1, ah.GetNumItemSearchResults(itemKey) or 0 do
    local r = ah.GetItemSearchResultInfo(itemKey, i)
    local price = r and (r.buyoutAmount or r.bidAmount)
    local suffix = r and SuffixOf(r.itemLink)
    if suffix ~= nil and suffix ~= 0 then
      suffixed = true
    end
    if price and price > 0 and suffix ~= nil and not r.containsOwnerItem then
      if suffix == mine then
        s.same, s.sameMin = s.same + 1, math.min(s.sameMin or price, price)
      else
        s.other, s.otherMin = s.other + 1, math.min(s.otherMin or price, price)
      end
    end
  end
  return suffixed and s or nil
end

-- The live unit prices of the selling item's key in the search results:
-- every copy (ours too: a copy of ours at or under a price is ahead of the
-- new one) and other sellers' only. With a suffix (known), only that
-- suffix's copies; with it unknown (nil), every copy.
local function LiveAsks(itemKey, suffix)
  local ah = C_AuctionHouse
  local asks, others = {}, {}
  if not (ah and ah.GetNumItemSearchResults and ah.GetItemSearchResultInfo) then
    return asks, others
  end
  for i = 1, ah.GetNumItemSearchResults(itemKey) or 0 do
    local r = ah.GetItemSearchResultInfo(itemKey, i)
    local total = r and r.buyoutAmount
    if total and total > 0 and (suffix == nil or SuffixOf(r.itemLink) == suffix) then
      local unit = math.floor(total / math.max(r.quantity or 1, 1))
      asks[#asks + 1] = unit
      if not r.containsOwnerItem then
        others[#others + 1] = unit
      end
    end
  end
  return asks, others
end

-- The Selling tab's note on a summary.
local function SuffixText(s)
  if s == nil then
    return nil
  end
  if s.same > 0 then
    return string.format("this suffix: %d listed from %s", s.same, Money(s.sameMin))
  end
  if s.other > 0 then
    return "this suffix: none listed (other suffixes from " .. Money(s.otherMin) .. ")"
  end
  return "this suffix: none listed"
end
ns.SuffixText = SuffixText

-- The post-time price. The advice's price for an auction was set when the
-- plan or the advice was written, from sales and the collector's snapshot;
-- by the time the item is posted other sellers may ask far less (Recipe:
-- Mightfish Steak, 2026-12-15: planned at 4g 27s 50c from a 4g 50s wall,
-- copies at 2g 50s and 3g 50s by the time it was posted). With the live
-- search in hand, each candidate price (the advice's, and 1c under each
-- other seller's copy of the same key) is scored as wow-trade scores an
-- auction (flags.go's outlook, auctionP): the buyers per check interval who
-- paid at least the price, shared with the live copies at or under it plus
-- ours, capped at POST_MAX_P; the expected profit is p × net - (1 - p) ×
-- deposit, net being the price after the cut less what the copy cost. The
-- best that nets at least POST_MIN_NET goes in the price box; the best
-- without that floor is kept too, for the post log. A relist after an
-- expiry stays at or under the step-down price, and a probe keeps its
-- plan's price (it is listed to learn whether that price sells).
local POST_MAX_P = 0.6      -- wow-trade's AuctionMaxP
local POST_MIN_NET = 3500   -- wow-trade's MinNetSale: the cost floor, for now (the user, 2026-12-14)
local CUT = {[110] = 0.05, [116] = 0.15}

-- p, net, expected profit and the copies at or under price, for an entry,
-- the live unit prices of its key (every seller's, ours too) and the check
-- interval.
local function PostScore(entry, asks, price, hours)
  local above, ahead = 0, 0
  for _, s in ipairs(entry.sales) do
    if s >= price then
      above = above + 1
    end
  end
  for _, a in ipairs(asks) do
    if a <= price then
      ahead = ahead + 1
    end
  end
  local p = math.min(POST_MAX_P, above * hours / entry.sale_hours / (ahead + 1))
  local net = math.floor(price * (1 - CUT[entry.house])) - (entry.cost or 0)
  return p, net, p * net - (1 - p) * (entry.deposit or 0), ahead
end
ns.PostScore = PostScore

-- The best candidate and the best without the cost floor, each {price, p,
-- net, ev, ahead}; nil, nil when the entry can't be scored (no sales, a
-- probe, a commodity's or stop's line). best is nil when no candidate clears
-- the floor. asks: every live unit price of the key; others: those of other
-- sellers (the candidates).
local function PostPrice(entry, asks, others, hours)
  if not (entry and entry.action == "list" and not entry.probe and type(entry.sales) == "table"
      and #entry.sales > 0 and (entry.sale_hours or 0) > 0 and CUT[entry.house or 0] and (hours or 0) > 0) then
    return nil, nil
  end
  local cap = (entry.expiries or 0) > 0 and (entry.price or 0) > 0 and entry.price or nil
  local candidates = {}
  if (entry.price or 0) > 0 then
    candidates[#candidates + 1] = entry.price
  end
  for _, a in ipairs(others) do
    if a > 1 then
      candidates[#candidates + 1] = a - 1
    end
  end
  local best, free
  local function better(c, than)
    return than == nil or c.ev > than.ev or (c.ev == than.ev and c.price > than.price)
  end
  for _, x in ipairs(candidates) do
    if cap == nil or x <= cap then
      local p, net, ev, ahead = PostScore(entry, asks, x, hours)
      local c = {price = x, p = p, net = net, ev = ev, ahead = ahead}
      if better(c, free) then
        free = c
      end
      if net >= POST_MIN_NET and better(c, best) then
        best = c
      end
    end
  end
  return best, free
end
ns.PostPrice = PostPrice

-- The Selling tab's note on a post-time price.
local function PostText(best, free)
  if best == nil then
    return "post-time: no price nets " .. Money(POST_MIN_NET) .. " over cost; the advice price stands"
  end
  local ahead = best.ahead == 0 and "first in line" or (best.ahead .. " ahead")
  local text = string.format("post at %s: %s, p %.2f, nets %s, expects %s", Money(best.price), ahead, best.p,
    Money(best.net), best.ev < 0 and ("-" .. Money(-best.ev)) or Money(best.ev))
  if free and free.price ~= best.price then
    text = text .. " (without the cost floor: " .. Money(free.price) .. ")"
  end
  return text
end

-- The latest post-time decision per item and suffix (SuffixKey), for the
-- post log: {at, advice, asks, best, free}.
local postDecisions = {}
-- A post is logged against a decision made at most this long before it.
local POST_DECISION_AGE = 15 * 60
-- Post log records are kept this long.
local POST_LOG_AGE = 60 * 24 * 3600

-- Appends a record of an auction posted with a post-time decision to
-- AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG (saved per account), for `wow-trade
-- pricing`: what was suggested, what the user posted, and the model's p and
-- expected profit at each, so the outcome can be set against them.
local function LogPost(itemID, suffix, unitPrice, duration, quantity, house)
  local key = SuffixKey(itemID, suffix or 0)
  local d = postDecisions[key]
  local now = time()
  if d == nil or now - d.at > POST_DECISION_AGE or unitPrice == nil or house ~= d.house then
    return
  end
  local log = AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG
  if type(log) ~= "table" or type(log.posts) ~= "table" then
    log = {posts = {}}
    AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG = log
  end
  local kept = {}
  for _, r in ipairs(log.posts) do
    if type(r) == "table" and now - (r.t or 0) < POST_LOG_AGE then
      kept[#kept + 1] = r
    end
  end
  log.posts = kept
  local p, net, ev, ahead = PostScore(d.entry, d.asks, unitPrice, intervalH)
  local r = {t = now, character = GetUnitName and GetUnitName("player") or nil, item = itemID, suffix = suffix or 0,
    house = house, hours = DURATION_HOURS[duration], qty = quantity, posted = unitPrice, posted_p = p,
    posted_net = net, posted_ev = ev, posted_ahead = ahead, advice = d.entry.price, cost = d.entry.cost,
    deposit = d.entry.deposit, asks = d.asks}
  if d.best then
    r.suggested, r.suggested_p, r.suggested_ev = d.best.price, d.best.p, d.best.ev
  end
  if d.free then
    r.free, r.free_p, r.free_ev = d.free.price, d.free.p, d.free.ev
  end
  table.insert(log.posts, r)
end
ns.LogPost = LogPost

-- The warnings for one post (unit price in copper, duration 1-3), for the
-- tests: a list of strings, empty when the post follows the advice. suffix
-- is the item's suffix bonus id (nil: unknown).
local function PostProblems(itemID, unitPrice, duration, house, suffix)
  local entry = Entry(itemID, suffix)
  local problems = {}
  if entry == nil then
    return problems
  end
  local name = entry.name or ("item " .. itemID)
  if entry.action == "stop" then
    table.insert(problems, name .. ": stop listing it")
    return problems
  end
  if entry.action == "hold" then
    table.insert(problems, name .. ": hold it for a later check (over this check's posts)")
    return problems
  end
  local want = HOUSES[entry.house or 0]
  if want and house and house ~= entry.house then
    table.insert(problems, name .. ": list it on " .. want.name .. ", not " .. HOUSES[house].name)
  elseif (entry.expiries or 0) > 0 and (entry.price or 0) > 0 and unitPrice
      and unitPrice > entry.price * PRICE_SLACK then
    table.insert(problems, string.format("%s: expired %d time%s in this price run; relist at ≤ %s, not %s",
      name, entry.expiries, entry.expiries == 1 and "" or "s", Money(entry.price), Money(unitPrice)))
  end
  -- Priced from another suffix: at or under the other suffixes' cheapest
  -- copy and under half the advice, while no copy of its own suffix is
  -- listed under half the advice (then its own market is that low too). An
  -- Ivycloth Sash of Shadow Wrath posted at the 14s of other suffixes sold
  -- within a minute, 2026-12-05.
  local s = suffix and suffixSearches[SuffixKey(itemID, suffix)]
  if s and s.otherMin and unitPrice and (entry.price or 0) > 0 and (house == nil or house == entry.house)
      and unitPrice <= s.otherMin * PRICE_SLACK and unitPrice < entry.price / 2
      and not (s.sameMin and s.sameMin < entry.price / 2) then
    table.insert(problems, string.format("%s: %s is another suffix's price (%s); the advice for this one is %s",
      name, Money(unitPrice), SuffixText(s), Money(entry.price)))
  end
  local hours = DURATION_HOURS[duration]
  if intervalH and hours and hours ~= intervalH then
    table.insert(problems, string.format("%s: posted for %dh; the check interval is %dh", name, hours, intervalH))
  end
  return problems
end
ns.PostProblems = PostProblems

local function ItemAt(location)
  local info = C_Container and C_Container.GetContainerItemInfo
    and C_Container.GetContainerItemInfo(location:GetBagAndSlot())
  local link = info and info.hyperlink
  return link and C_Item.GetItemInfoInstant(link), link
end

-- quantity: an auction's (PostItem), logged against its post-time
-- decision; nil for a commodity.
local function CheckPost(location, duration, unitPrice, quantity)
  local ok, itemID, link = pcall(ItemAt, location)
  if not ok or itemID == nil then
    return
  end
  local suffix = SuffixOf(link)
  for _, text in ipairs(PostProblems(itemID, unitPrice, duration, currentHouse, suffix)) do
    Warn(text)
  end
  if quantity then
    pcall(LogPost, itemID, suffix, unitPrice, duration, quantity, currentHouse)
  end
end

local function HookPosts()
  local ah = C_AuctionHouse
  if not (ah and ah.PostItem and ah.PostCommodity) then
    return
  end
  hooksecurefunc(ah, "PostItem", function(location, duration, quantity, bid, buyout)
    CheckPost(location, duration, buyout and quantity and quantity > 0 and buyout / quantity or nil, quantity)
  end)
  hooksecurefunc(ah, "PostCommodity", function(location, duration, quantity, unitPrice)
    CheckPost(location, duration, unitPrice)
  end)
  local events = CreateFrame("Frame")
  events:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_SHOW")
  events:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_HIDE")
  events:SetScript("OnEvent", function(_, event, paneType)
    if paneType ~= Enum.PlayerInteractionType.Auctioneer then
      return
    end
    if event == "PLAYER_INTERACTION_MANAGER_FRAME_HIDE" then
      currentHouse = nil
      return
    end
    -- Alliance's house is 110; a Horde auctioneer's house isn't one we
    -- advise on, so it gets no house check.
    local faction = UnitFactionGroup("npc")
    if faction == "Alliance" then
      currentHouse = 110
    elseif faction == "Horde" then
      currentHouse = nil
    else
      currentHouse = 116
    end
  end)
end


-- The Selling tab. Auctionator fills the price box from its price database
-- and then from the cheapest listing its search returns, which for gear with
-- a random suffix can be another suffix's (an Ivycloth Sash of Shadow Wrath
-- bought at 1g 19s was offered 14s). For an auction with a "list" advice at
-- the open house, our price goes in the box instead once the search is in
-- (the post-time price, or the advice's when it can't be scored; see
-- ApplySellAdvice for the wait); a commodity keeps Auctionator's price (the advice for those is
-- the floor, and its search is the fresher one). A line beside the item's
-- name says what the advice is, whatever was filled in. The duration is set
-- to the check interval. Clicking a listing or typing still changes the price.
local DURATION_VALUES = {[2] = 12, [8] = 24, [24] = 48} -- hours -> Auctionator's radio value

-- Temporary trace of the Selling tab (until 2026-12-22; an assertion in
-- modules/desktop/wow/addons.nix fails the build past it): every hooked
-- method's entry and exit, every write to the price box with its caller, and
-- what ApplySellAdvice decided, in AUCTIONATOR_NEUTRAL_HOUSE_SELLTRACE (the
-- last SELL_TRACE_MAX records), to find why a recipe at Booty Bay kept the
-- plan's price over the post-time price.
local SELL_TRACE_MAX = 400
local function Trace(rec)
  local t = AUCTIONATOR_NEUTRAL_HOUSE_SELLTRACE
  if type(t) ~= "table" then
    t = {}
    AUCTIONATOR_NEUTRAL_HOUSE_SELLTRACE = t
  end
  rec.t = time and time() or nil
  rec.ms = debugprofilestop and math.floor(debugprofilestop()) or nil
  t[#t + 1] = rec
  while #t > SELL_TRACE_MAX do
    table.remove(t, 1)
  end
end

local function BoxAmount(frame)
  local ok, v = pcall(function() return frame.Price:GetAmount() end)
  return ok and v or nil
end

-- The Selling tab's line for an item at a house (nil: none), and the price to
-- put in the box (nil: leave Auctionator's). A probe's line starts with
-- "PROBE", commodity or auction, right house or wrong.
local function SellAdvice(itemID, isCommodity, house, suffix)
  local entry = Entry(itemID, suffix)
  local lines = TipLines(entry, true)
  if lines == nil then
    return nil
  end
  if entry.action == "stop" or entry.action == "hold" then
    return lines[1][1] .. ": " .. lines[1][2]
  end
  local want = HOUSES[entry.house]
  local name = Colour(want.hex, want.name)
  local probe = entry.probe and Colour(PROBE.hex, "PROBE") .. "  ·  " or ""
  if house and house ~= entry.house then
    return probe .. Colour(STOP.hex, "Wrong house:") .. " list on " .. name
  end
  if isCommodity then
    return probe .. "List on " .. name .. White(" at the floor")
  end
  local price = entry.price or 0
  return probe .. lines[1][1] .. " " .. lines[1][2], house == entry.house and price > 0 and price or nil
end
ns.SellAdvice = SellAdvice

local function SellLabel(frame)
  local label = frame.neutralHouseAdvice
  if label == nil and frame.CreateFontString and frame.TitleArea and frame.TitleArea.Text then
    label = frame:CreateFontString(nil, "ARTWORK", "GameFontNormal")
    label:SetPoint("LEFT", frame.TitleArea.Text, "RIGHT", 12, 0)
    frame.neutralHouseAdvice = label
  end
  return label
end

-- How long the Selling tab waits for the live search before an auction the
-- post-time price would score gets the advice's price instead. The search
-- usually lands in a fraction of a second; the server sometimes ignores one.
local POST_WAIT = 3

-- Shows the line and fills the price for the frame's item; newItem when the
-- item was just chosen (the duration is set only then). itemKey: the search
-- whose results just came in (ProcessItemResults), for the suffix note.
--
-- An auction the post-time price can score gets no price from us until its
-- live search is in: the advice's price was set from older data, and put in
-- the box first it looked like the decision whenever the search was slow or
-- never came (Recipe: Savory Whimsyfin Delight at Booty Bay, 2026-12-15:
-- 13g 77s planned, copies at 12g 69s 98c by then). Auctionator's own price
-- stays meanwhile, and the line says the listings are awaited; after
-- POST_WAIT without them the advice's price goes in, labelled as such.
local function ApplySellAdvice(frame, newItem, itemKey)
  local info = frame.itemInfo
  local text, price
  if info and info.itemID then
    text, price = SellAdvice(info.itemID, info.isCommodity, currentHouse, SuffixOf(info.itemLink))
  end
  -- A new item clears what was decided for another one (itemInfo is a new
  -- table per item chosen; a search that came in first for this one stands).
  if info == nil or (newItem and frame.neutralHouseFor ~= info) then
    frame.neutralHouseSuffix, frame.neutralHousePost, frame.neutralHousePostPrice = nil, nil, nil
    frame.neutralHouseFor, frame.neutralHouseWait, frame.neutralHouseNoLive = nil, nil, nil
  end
  if newItem and price and info and not info.isCommodity and frame.neutralHouseFor ~= info
      and C_Timer and C_Timer.After then
    local _, scorable = PostPrice(Entry(info.itemID, SuffixOf(info.itemLink)), {}, {}, intervalH)
    if scorable then
      local token = {}
      frame.neutralHouseWait = token
      C_Timer.After(POST_WAIT, function()
        if frame.neutralHouseWait == token and frame.itemInfo == info then
          frame.neutralHouseWait, frame.neutralHouseNoLive = nil, true
          pcall(ApplySellAdvice, frame, false, nil)
        end
      end)
    end
  end
  if itemKey ~= nil and info then
    frame.neutralHouseWait, frame.neutralHouseNoLive = nil, nil
  end
  if itemKey ~= nil and info and info.itemID and not info.isCommodity then
    frame.neutralHouseFor = info
    local suffix = SuffixOf(info.itemLink)
    local s = SuffixSummary(itemKey, info.itemLink)
    frame.neutralHouseSuffix = SuffixText(s)
    if suffix ~= nil then
      suffixSearches[SuffixKey(info.itemID, suffix)] = s
    end
    -- The post-time price, only where the advice's price would go in the box.
    if price then
      local entry = Entry(info.itemID, suffix)
      local asks, others = LiveAsks(itemKey, suffix)
      local best, free = PostPrice(entry, asks, others, intervalH)
      if free then
        frame.neutralHousePost = PostText(best, free)
        frame.neutralHousePostPrice = best and best.price or nil
        postDecisions[SuffixKey(info.itemID, suffix or 0)] = {at = time(), house = currentHouse, entry = entry,
          asks = asks, best = best, free = free}
      end
    end
  end
  local advicePrice = price
  local waitText
  if price and frame.neutralHousePostPrice then
    price = frame.neutralHousePostPrice
  elseif price and frame.neutralHouseWait then
    price, waitText = nil, "post-time: waiting for the live listings"
  elseif price and frame.neutralHouseNoLive then
    waitText = "post-time: no live listings came back; the plan's price"
  end
  pcall(function()
    local nAsks, rows
    if itemKey ~= nil and C_AuctionHouse and C_AuctionHouse.GetNumItemSearchResults then
      nAsks = C_AuctionHouse.GetNumItemSearchResults(itemKey)
      rows = {}
      for i = 1, nAsks or 0 do
        local r = C_AuctionHouse.GetItemSearchResultInfo(itemKey, i)
        if r then
          rows[#rows + 1] = string.format("buyout=%s bid=%s qty=%s own=%s owners=%s suffix=%s", tostring(r.buyoutAmount),
            tostring(r.bidAmount), tostring(r.quantity), tostring(r.containsOwnerItem),
            type(r.owners) == "table" and table.concat(r.owners, "/") or tostring(r.owners), tostring(SuffixOf(r.itemLink)))
        end
      end
    end
    local e = info and info.itemID and Entry(info.itemID, SuffixOf(info.itemLink))
    Trace({ev = "apply", item = info and info.itemID, newItem = newItem, hasKey = itemKey ~= nil,
      results = nAsks, rows = rows, wait = frame.neutralHouseWait ~= nil, noLive = frame.neutralHouseNoLive, commodity = info and info.isCommodity, house = currentHouse,
      entryHouse = e and e.house, entryAction = e and e.action, entryPrice = e and e.price,
      sales = e and type(e.sales) == "table" and #e.sales or nil, saleHours = e and e.sale_hours,
      interval = intervalH, advice = advicePrice, post = frame.neutralHousePostPrice,
      postText = frame.neutralHousePost, final = price, box = BoxAmount(frame)})
  end)
  if frame.neutralHouseSuffix then
    text = (text and text ~= "" and (text .. "  ·  ") or "") .. White(frame.neutralHouseSuffix)
  end
  if frame.neutralHousePost then
    text = (text and text ~= "" and (text .. "  ·  ") or "") .. White(frame.neutralHousePost)
  elseif waitText then
    text = (text and text ~= "" and (text .. "  ·  ") or "") .. White(waitText)
  end
  local label = SellLabel(frame)
  if label then
    label:SetText(text or "")
  end
  if price then
    frame:UpdateSalesPrice(price)
  end
  local duration = DURATION_VALUES[intervalH or 0]
  if newItem and text and duration and Entry(info.itemID, SuffixOf(info.itemLink)).action == "list"
      and frame.Duration and frame.Duration.SetSelectedValue then
    frame.Duration:SetSelectedValue(duration)
  end
end

-- Auctionator's frames copy the mixin's methods when the auction house first
-- opens, after this file has run, so the mixin is what gets wrapped. A
-- failure in our part never stops Auctionator's.
local SELL_METHODS = {"UpdateForNewItem", "UpdateForNoItem", "ProcessItemResults", "UpdateSalesPrice"}

local function HookSelling()
  local mixin = AuctionatorSaleItemMixin
  if type(mixin) ~= "table" then
    return
  end
  for _, method in ipairs(SELL_METHODS) do
    if type(mixin[method]) ~= "function" then
      return
    end
  end
  for _, method in ipairs({"UpdateForNewItem", "UpdateForNoItem", "ProcessItemResults"}) do
    local original = mixin[method]
    mixin[method] = function(self, ...)
      pcall(Trace, {ev = "enter", method = method, item = self.itemInfo and self.itemInfo.itemID, box = BoxAmount(self)})
      original(self, ...)
      pcall(Trace, {ev = "exit", method = method, item = self.itemInfo and self.itemInfo.itemID, box = BoxAmount(self)})
      local ok, err = pcall(ApplySellAdvice, self, method == "UpdateForNewItem", method == "ProcessItemResults" and (...) or nil)
      if not ok then
        pcall(Trace, {ev = "error", method = method, err = tostring(err)})
      end
    end
  end
  local updatePrice = mixin.UpdateSalesPrice
  mixin.UpdateSalesPrice = function(self, salesPrice, ...)
    pcall(Trace, {ev = "price", item = self.itemInfo and self.itemInfo.itemID, value = salesPrice,
      stack = debugstack and debugstack(2, 4, 0) or nil})
    return updatePrice(self, salesPrice, ...)
  end
end

-- A scan makes a bargain list while the game runs, so the bargain table
-- alone is reason to hook.
if advice ~= nil or ns.buyList ~= nil or type(AUCTIONATOR_NEUTRAL_HOUSE_VALUES) == "table" then
  HookTooltip()
  HookBags()
  HookCommand()
  HookPosts()
  HookSelling()
end
