-- AuctionatorNeutralHouse deposits: a Deposit column in Auctionator's
-- Cancelling tab, "<unused> (<percent>%)": the unused part of the deposit
-- (the deposit times the share of the listing's time still left), and that
-- share. Cancelling forfeits the whole deposit, as expiring does. The column
-- sorts by the unused part. It is one narrow column because the tab's other
-- columns have fixed widths, and every pixel added comes out of the item names.
--
-- The owned-auction list has no deposit or duration, so this records both when
-- an item is posted (C_AuctionHouse.PostItem / PostCommodity, whoever calls
-- them) in AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS, per character. A post is tied to
-- its auction ID by AUCTION_HOUSE_AUCTION_CREATED where the client sends it,
-- and otherwise when the Cancelling tab lists an unrecorded auction of the
-- same item, no more units than were posted, and a time left that matches when
-- the post expires. A partly sold auction's deposit is scaled to the units
-- still listed (sold units get their share back).
--
-- An auction with no recorded post (posted before this addon recorded it, or
-- from another PC) gets an estimate: vendor sell price x the house's deposit
-- rate x units, with the duration guessed as Auctionator's default duration if
-- the time left fits it, else the shortest one that does. Estimates start
-- with "~". The rates are the measured ones in
-- docs/wow-forever-auction-house.md ("Fees").
--
-- A commodity on the neutral house is charged the faction rate, a fifth of
-- what CalculateCommodityDeposit quotes there; what is recorded is the charge.
--
-- That fifth looks like the game's mistake, so it may be patched. Each drop in
-- gold after such a post is compared with the quote: a fifth of it is as
-- expected; two posts in a row charged the whole quote are said in chat and
-- on screen, once per login or /reload. Nothing is adjusted. The last expected
-- charge and the last whole one are kept in
-- AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS.charge.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

-- Forever's post durations 1, 2, 3 (Auctionator.Constants.Durations).
local DURATION_SECONDS = {2 * 3600, 8 * 3600, 24 * 3600}
-- How far an auction's time left may be from the recorded post's, in seconds.
local MATCH_SLACK = 120
local DEPOSIT_FIELD, UNUSED_FIELD, SOURCE_FIELD = "depositLost", "depositUnused", "depositSource"
local TEXT_FIELD = "depositText"
-- Deposit as a share of the vendor sell price, by duration 1, 2, 3.
local FACTION_RATE = {0.05, 0.20, 0.60}
local NEUTRAL_RATE = {0.25, 1.00, 3.00}
-- Auctionator's AUCTION_DURATION setting (12/24/48, relabelled 2h/8h/24h in
-- Forever) -> duration 1, 2, 3.
local CONFIG_DURATION = {[12] = 1, [24] = 2, [48] = 3}

local function AtNeutralHouse()
  local faction = UnitFactionGroup("npc")
  return faction ~= "Alliance" and faction ~= "Horde"
end

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

-- Saved variables load after this file runs, so read the global on each use.
-- pending: posts not yet tied to an auction; auctions: auctionID -> post.
local function Store()
  local store = AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS
  if type(store) ~= "table" or type(store.pending) ~= "table" or type(store.auctions) ~= "table" then
    store = {pending = {}, auctions = {}}
    AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS = store
  end
  return store
end

local function Expired(post, now)
  return post.posted + post.duration < now
end

local function Prune()
  local store, now = Store(), time()
  for id, post in pairs(store.auctions) do
    if Expired(post, now) then
      store.auctions[id] = nil
    end
  end
  local live = {}
  for _, post in ipairs(store.pending) do
    if not Expired(post, now) then
      live[#live + 1] = post
    end
  end
  store.pending = live
end

local function Record(itemID, duration, quantity, deposit)
  local seconds = DURATION_SECONDS[duration]
  if itemID == nil or seconds == nil or deposit == nil or quantity == nil or quantity < 1 then
    return
  end
  table.insert(Store().pending, {
    itemID = itemID, quantity = quantity, deposit = deposit,
    duration = seconds, posted = time(),
  })
end

local function ItemIDAt(location)
  local info = C_Container.GetContainerItemInfo(location:GetBagAndSlot())
  return info and info.hyperlink and C_Item.GetItemInfoInstant(info.hyperlink)
end

-- AUCTION_HOUSE_AUCTION_CREATED: the oldest recent pending post is this
-- auction. Older ones are posts the server refused.
local CREATED_WITHIN = 30
local function OnAuctionCreated(auctionID)
  local store, now = Store(), time()
  while store.pending[1] and store.pending[1].posted < now - CREATED_WITHIN do
    table.remove(store.pending, 1)
  end
  local post = table.remove(store.pending, 1)
  if post and auctionID then
    store.auctions[auctionID] = post
  end
end

-- Ties unrecorded rows to pending posts, closest expiry first.
local function MatchPending(entries)
  local store, now = Store(), time()
  for _, entry in ipairs(entries) do
    if entry.id ~= nil and store.auctions[entry.id] == nil
        and entry.itemKey and entry.timeLeft and entry.quantity then
      local best, bestGap
      for i, post in ipairs(store.pending) do
        local gap = math.abs(post.posted + post.duration - now - entry.timeLeft)
        if post.itemID == entry.itemKey.itemID and entry.quantity <= post.quantity
            and gap <= MATCH_SLACK and (bestGap == nil or gap < bestGap) then
          best, bestGap = i, gap
        end
      end
      if best then
        store.auctions[entry.id] = table.remove(store.pending, best)
      end
    end
  end
end

local function GuessDuration(timeLeft)
  local config = Auctionator.Config and Auctionator.Config.Options.AUCTION_DURATION
    and CONFIG_DURATION[Auctionator.Config.Get(Auctionator.Config.Options.AUCTION_DURATION)]
  if config and timeLeft <= DURATION_SECONDS[config] then
    return config
  end
  for d, seconds in ipairs(DURATION_SECONDS) do
    if timeLeft <= seconds then
      return d
    end
  end
end

-- Estimated deposit and duration of an auction with no recorded post.
local function Estimate(entry)
  if not (entry.timeLeft and entry.quantity and entry.itemKey) then
    return
  end
  local stack, _, _, sellPrice = select(8, C_Item.GetItemInfo(entry.itemLink or entry.itemKey.itemID))
  local duration = GuessDuration(entry.timeLeft)
  if sellPrice == nil or duration == nil then
    return
  end
  -- What stacks is a commodity.
  local commodity = (stack or 1) > 1
  local rate = (AtNeutralHouse() and not commodity and NEUTRAL_RATE or FACTION_RATE)[duration]
  -- The minimum deposit is 1c.
  return math.max(1, math.floor(sellPrice * rate * entry.quantity)), DURATION_SECONDS[duration]
end

local function Money(amount)
  if GetCoinTextureString then
    return GetCoinTextureString(amount)
  end
  return Auctionator.Utilities.CreatePaddedMoneyString(amount)
end

local function Fill(entries)
  local store, now = Store(), time()
  for _, entry in ipairs(entries) do
    local post = entry.id ~= nil and store.auctions[entry.id]
    if post then
      local units = math.min(entry.quantity or post.quantity, post.quantity)
      local lost = math.floor(post.deposit * units / post.quantity + 0.5)
      local left = math.max(0, math.min(post.duration, post.posted + post.duration - now))
      entry[DEPOSIT_FIELD] = lost
      entry[UNUSED_FIELD] = math.floor(lost * left / post.duration + 0.5)
      entry[SOURCE_FIELD] = "post"
      entry.depositShare = left / post.duration
    else
      local lost, duration = Estimate(entry)
      if lost then
        entry[DEPOSIT_FIELD] = lost
        entry[UNUSED_FIELD] = math.floor(lost * entry.timeLeft / duration + 0.5)
        entry[SOURCE_FIELD] = "estimate"
        entry.depositShare = entry.timeLeft / duration
      end
    end
    if entry[DEPOSIT_FIELD] then
      entry[TEXT_FIELD] = (entry[SOURCE_FIELD] == "estimate" and "~" or "")
        .. Money(entry[UNUSED_FIELD])
        .. string.format(" (%d%%)", math.floor(entry.depositShare * 100 + 0.5))
    end
  end
end

-- Watches what commodity posts on the neutral house take from the purse.
local CHARGE_WITHIN = 30 -- seconds a post's charge is waited for
local CHARGE_MIN = 100   -- copper: below it rounding hides the difference
local quotes = {}        -- {itemID, duration, quantity, quote, at}, oldest first
local purse              -- gold at the last change
local warned = false

local function WatchQuote(itemID, duration, quantity, quote)
  if type(GetMoney) ~= "function" or quote < CHARGE_MIN then
    return
  end
  purse = purse or GetMoney()
  table.insert(quotes, {itemID = itemID, duration = duration, quantity = quantity, quote = quote, at = time()})
end

local function Warn(q)
  if warned then
    return
  end
  warned = true
  local sellPrice = select(11, C_Item.GetItemInfo(q.itemID))
  local rate = FACTION_RATE[q.duration]
  local text
  if sellPrice and rate and q.quote < 2 * sellPrice * rate * q.quantity then
    text = "Blackwater commodity deposits: the quote is no longer five times the charge (the charge itself is unchanged)"
  else
    text = "Blackwater now charges the FULL commodity deposit, not a fifth of it"
  end
  text = text .. string.format(": quoted %s, charged the same", GetMoneyString and GetMoneyString(q.quote) or (q.quote .. "c"))
  Message("|cffff3333" .. text .. "|r")
  if UIErrorsFrame and UIErrorsFrame.AddMessage then
    UIErrorsFrame:AddMessage(text, 1, 0.2, 0.2)
  end
end

local function OnMoney()
  local before = purse
  purse = GetMoney()
  local now = time()
  while quotes[1] and quotes[1].at < now - CHARGE_WITHIN do
    table.remove(quotes, 1)
  end
  local drop = before and before - purse or 0
  if drop <= 0 then
    return
  end
  local function Take(share, slack)
    for i, q in ipairs(quotes) do
      if math.abs(drop - q.quote * share) <= slack then
        return table.remove(quotes, i)
      end
    end
  end
  local store = Store()
  store.charge = store.charge or {}
  local charge = store.charge
  -- A fifth first: one post's fifth can be another's whole quote.
  local q = Take(1 / 5, 2)
  if q then
    charge.fifth = {at = now, itemID = q.itemID, quote = q.quote, charged = drop}
    charge.wholeInARow = 0
    return
  end
  q = Take(1, 1)
  if q then
    charge.whole = {at = now, itemID = q.itemID, quote = q.quote, charged = drop}
    charge.wholeInARow = (charge.wholeInARow or 0) + 1
    if charge.wholeInARow >= 2 then
      Warn(q)
    end
  end
end

local function Hook()
  local provider = AuctionatorCancellingDataProviderMixin
  local ah = C_AuctionHouse
  if not (provider and provider.GetTableLayout and provider.AppendEntries and provider.Sort
      and ah and ah.PostItem and ah.PostCommodity and ah.CalculateItemDeposit
      and ah.CalculateCommodityDeposit and C_Container and C_Container.GetContainerItemInfo
      and Auctionator.Utilities.NumberComparator and C_Item and C_Item.GetItemInfo
      and (GetCoinTextureString or Auctionator.Utilities.CreatePaddedMoneyString)) then
    Message("Auctionator's Cancelling tab or the posting API not found; no deposit columns")
    return
  end

  hooksecurefunc(ah, "PostItem", function(location, duration, quantity)
    Record(ItemIDAt(location), duration, quantity,
      ah.CalculateItemDeposit(location, duration, quantity))
  end)
  hooksecurefunc(ah, "PostCommodity", function(location, duration, quantity)
    local itemID = ItemIDAt(location)
    local deposit = itemID and ah.CalculateCommodityDeposit(itemID, duration, quantity)
    if deposit and AtNeutralHouse() then
      pcall(WatchQuote, itemID, duration, quantity, deposit)
      deposit = math.max(1, math.floor(deposit / 5))
    end
    Record(itemID, duration, quantity, deposit)
  end)

  local frame = CreateFrame("Frame")
  -- Not every client has this event, and registering an unknown one is an error.
  if pcall(frame.RegisterEvent, frame, "AUCTION_HOUSE_AUCTION_CREATED") then
    frame:SetScript("OnEvent", function(_, _, auctionID) OnAuctionCreated(auctionID) end)
  end

  if type(GetMoney) == "function" then
    local money = CreateFrame("Frame")
    money:RegisterEvent("PLAYER_MONEY")
    money:SetScript("OnEvent", function() pcall(OnMoney) end)
  end

  -- The Cancelling tab's frame copies these from the mixin when the AH first
  -- opens, after this has run.
  local getTableLayout = provider.GetTableLayout
  local layouts = setmetatable({}, {__mode = "k"})
  function provider:GetTableLayout(...)
    local layout = getTableLayout(self, ...)
    local extended = layouts[layout]
    if extended == nil then
      extended = {}
      for i, column in ipairs(layout) do
        extended[i] = column
      end
      table.insert(extended, {
        headerTemplate = "AuctionatorStringColumnHeaderTemplate",
        headerText = "Deposit",
        headerParameters = {UNUSED_FIELD},
        cellTemplate = "AuctionatorStringCellTemplate",
        cellParameters = {TEXT_FIELD},
        width = 120,
      })
      layouts[layout] = extended
    end
    return extended
  end

  local appendEntries = provider.AppendEntries
  function provider:AppendEntries(entries, ...)
    Prune()
    MatchPending(entries)
    Fill(entries)
    return appendEntries(self, entries, ...)
  end

  local sort = provider.Sort
  function provider:Sort(fieldName, sortDirection, ...)
    if fieldName ~= UNUSED_FIELD then
      return sort(self, fieldName, sortDirection, ...)
    end
    local comparator = Auctionator.Utilities.NumberComparator(sortDirection, fieldName)
    table.sort(self.results, comparator)
    self:SetDirty()
  end
end

Hook()
