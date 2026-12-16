-- AuctionatorNeutralHouse cancel advice: in Auctionator's Cancelling tab,
-- highlights the rows of the auctions the homelab says to cancel now and
-- post again, and adds a "Cancel?" column. For a reprice (post again under
-- ours) or a repost (post again at our price: the newest listing at a price
-- sells first) it shows "+<gain>", what cancelling and posting again adds
-- over leaving the auction; otherwise "To <house>" (move it) or "Stop". The
-- column sorts by that gain. The price to post again at is in `wow-trade
-- advice --md`. A click on a highlighted row cancels it, as on any row.
--
-- The advice comes from `wow-trade advice` (packages/wow-trade/cancel.go):
-- each of the bank alt's live auctions judged offline against the
-- collector's latest snapshot (the queue ahead of a commodity, other
-- sellers' cheaper copies of an auction, the time left, the advice price),
-- written by `wow-addons advice --cancel` into AuctionatorNeutralHouse_Advice
-- as AUCTIONATOR_NEUTRAL_HOUSE_ADVICE.cancel, keyed by auction id. A new post
-- gets a new auction id, so a reposted auction is never highlighted again.
-- Advice over MAX_AGE old is not shown: the market it judged has moved.
--
-- The tab's width is fixed, and the name column gets what the others leave,
-- so the first time it adds its column it hides Auctionator's "Undercut?" and
-- "Items Ahead" columns (filled only by Auctionator's Undercut Scan, which
-- this advice replaces); a right-click on the header shows them again, and
-- that choice stays (AUCTIONATOR_NEUTRAL_HOUSE_CANCEL.hidUndercutColumns).
--
-- Stuck cancels: a click greys the row and puts its auction id in the tab's
-- waitingforCancellation, which Auctionator empties only on a UI reload; a
-- row whose id is there is drawn grey on every refresh. If the server never
-- answers the cancel with AUCTION_CANCELED (it refused or dropped it, or the
-- client blocked the call), the row stays grey until /reload. After
-- STUCK_SECONDS with no answer this takes the id off that list, redraws the
-- tab and asks for the owned auctions again; if the auction is still listed
-- it says so in chat, with the error the client showed since the click, and
-- the row can be clicked again.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local MAX_AGE = 3 * 3600
local TEXT_FIELD, SORT_FIELD, ADVICE_FIELD = "nhCancelText", "nhCancelGain", "nhCancel"
local HOUSE_NAMES = {[110] = "Stormwind", [116] = "Booty Bay"}
-- Row tint by action: green to post again here, the house's colour to move
-- (as Advice.lua's rings), red to stop.
local TINT = {
  reprice = {0.2, 0.85, 0.3},
  repost = {0.2, 0.85, 0.3},
  stop = {1.0, 0.15, 0.15},
  [110] = {0.25, 0.66, 1.0},
  [116] = {1.0, 0.6, 0.18},
}
local ALPHA = 0.3

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

local function Money(copper)
  if GetCoinTextureString then
    return GetCoinTextureString(copper)
  end
  return Auctionator.Utilities.CreatePaddedMoneyString(copper)
end

-- The cancel advice by auction id; nil when there is none or it is stale.
-- Saved variables and data addons load after this file runs, so read the
-- global on each use.
local function Advice()
  local data = AUCTIONATOR_NEUTRAL_HOUSE_ADVICE
  if type(data) ~= "table" or type(data.cancel) ~= "table" or type(data.generated) ~= "number" then
    return nil
  end
  if time() - data.generated > MAX_AGE then
    return nil
  end
  return data.cancel
end

local function Text(c)
  if c.action == "reprice" or c.action == "repost" then
    return "+" .. Money(c.gain or 0)
  elseif c.action == "move" then
    return "To " .. (HOUSE_NAMES[c.house] or tostring(c.house))
  elseif c.action == "stop" then
    return "Stop"
  end
end

local function Tint(c)
  if c.action == "move" then
    return TINT[c.house]
  end
  return TINT[c.action]
end

local function Fill(entries)
  local advice = Advice()
  local count, gain = 0, 0
  for _, entry in ipairs(entries) do
    local c = advice and entry.id ~= nil and advice[entry.id]
    if c then
      entry[ADVICE_FIELD] = c
      entry[TEXT_FIELD] = Text(c)
      entry[SORT_FIELD] = c.gain or 0
      count, gain = count + 1, gain + (c.gain or 0)
    else
      entry[ADVICE_FIELD], entry[TEXT_FIELD], entry[SORT_FIELD] = nil, nil, -1
    end
  end
  return count, gain
end

local function Hook()
  local provider = AuctionatorCancellingDataProviderMixin
  local row = AuctionatorCancellingListResultsRowMixin
  if not (provider and provider.GetTableLayout and provider.AppendEntries and provider.Sort
      and row and row.Populate and Auctionator.Utilities.NumberComparator) then
    Message("Auctionator's Cancelling tab not found; no cancel advice")
    return
  end

  -- The tab's frame copies these from the mixins when the AH first opens,
  -- after this has run.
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
        headerText = "Cancel?",
        headerParameters = {SORT_FIELD},
        cellTemplate = "AuctionatorStringCellTemplate",
        cellParameters = {TEXT_FIELD},
        width = 110,
      })
      layouts[layout] = extended
    end
    return extended
  end

  -- One chat line per list of the tab that has advice: how many to cancel.
  local told
  local appendEntries = provider.AppendEntries
  function provider:AppendEntries(entries, isLastSetOfResults, ...)
    local count, gain = Fill(entries)
    self.nhCancelCount = (self.nhCancelCount or 0) + count
    self.nhCancelGain = (self.nhCancelGain or 0) + gain
    local r = {appendEntries(self, entries, isLastSetOfResults, ...)}
    if isLastSetOfResults then
      if self.nhCancelCount > 0 and told ~= self.nhCancelCount then
        Message(string.format("%d auctions to cancel and post again (highlighted; the Cancel? column says how), adding about %s",
          self.nhCancelCount, Money(self.nhCancelGain)))
      end
      told = self.nhCancelCount
      self.nhCancelCount, self.nhCancelGain = 0, 0
    end
    return unpack(r)
  end

  -- Once: hide the undercut-scan columns to give the names room.
  local getColumnHideStates = provider.GetColumnHideStates
  if getColumnHideStates then
    function provider:GetColumnHideStates(...)
      local states = getColumnHideStates(self, ...)
      if type(states) == "table" then
        if type(AUCTIONATOR_NEUTRAL_HOUSE_CANCEL) ~= "table" then
          AUCTIONATOR_NEUTRAL_HOUSE_CANCEL = {}
        end
        local saved = AUCTIONATOR_NEUTRAL_HOUSE_CANCEL
        if not saved.hidUndercutColumns then
          for _, header in ipairs({AUCTIONATOR_L_IS_UNDERCUT, AUCTIONATOR_L_ITEMS_AHEAD}) do
            if header then
              states[header] = true
            end
          end
          saved.hidUndercutColumns = true
        end
      end
      return states
    end
  end

  local sort = provider.Sort
  function provider:Sort(fieldName, sortDirection, ...)
    if fieldName ~= SORT_FIELD then
      return sort(self, fieldName, sortDirection, ...)
    end
    local comparator = Auctionator.Utilities.NumberComparator(sortDirection, fieldName)
    table.sort(self.results, comparator)
    self:SetDirty()
  end

  local populate = row.Populate
  function row:Populate(rowData, ...)
    populate(self, rowData, ...)
    local c = rowData and rowData[ADVICE_FIELD]
    local tint = c and not rowData.cancelled and Tint(c)
    if tint and not self.nhCancelHighlight and self.CreateTexture then
      self.nhCancelHighlight = self:CreateTexture(nil, "BACKGROUND")
      self.nhCancelHighlight:SetAllPoints(self)
    end
    if self.nhCancelHighlight then
      if tint then
        self.nhCancelHighlight:SetColorTexture(tint[1], tint[2], tint[3], ALPHA)
      end
      self.nhCancelHighlight:SetShown(tint ~= nil and tint ~= false)
    end
  end
end

local STUCK_SECONDS = 5

local function HookStuckCancels()
  local provider = AuctionatorCancellingDataProviderMixin
  local events = Auctionator.Cancelling and Auctionator.Cancelling.Events
  if not (provider and provider.ReceiveEvent and provider.NoQueryRefresh and events and events.CancelConfirmed
      and C_Timer and C_AuctionHouse and C_AuctionHouse.GetNumOwnedAuctions and Auctionator.AH
      and Auctionator.AH.QueryOwnedAuctions and CreateFrame and GetTime) then
    Message("Auctionator's Cancelling tab not found; greyed cancels are not recovered")
    return
  end

  local sent = {}      -- auction id -> GetTime() its cancel was sent
  local checking = {}  -- auction id -> that time, while the owned list is asked again
  local lastError      -- {at = GetTime(), text = ...}

  local function StillListed(id)
    for i = 1, C_AuctionHouse.GetNumOwnedAuctions() do
      local info = C_AuctionHouse.GetOwnedAuctionInfo(i)
      if info and info.auctionID == id then
        return info.status == 0 and info
      end
    end
  end

  local function Report()
    for id, at in pairs(checking) do
      checking[id] = nil
      local info = StillListed(id)
      if info then
        local why = (lastError and lastError.at >= at) and lastError.text or "no answer from the server"
        Message(string.format("the cancel of %s did not go through (%s); click it to try again",
          info.itemLink or ("auction " .. tostring(id)), why))
      end
    end
  end

  local function Unstick(tab, id, at)
    if sent[id] ~= at then
      return
    end
    sent[id] = nil
    local waiting = tab.waitingforCancellation
    if type(waiting) == "table" then
      for i = #waiting, 1, -1 do
        if waiting[i] == id then
          table.remove(waiting, i)
        end
      end
    end
    checking[id] = at
    if tab.IsVisible == nil or tab:IsVisible() then
      tab:NoQueryRefresh()
    end
    Auctionator.AH.QueryOwnedAuctions({{sortOrder = 1, reverseSort = false}})
    -- If the owned list does not come back either, say so from what is known.
    C_Timer.After(STUCK_SECONDS, function()
      if checking[id] == at then
        Report()
      end
    end)
  end

  local frame = CreateFrame("Frame")
  for _, event in ipairs({"AUCTION_CANCELED", "OWNED_AUCTIONS_UPDATED", "UI_ERROR_MESSAGE",
      "ADDON_ACTION_BLOCKED", "ADDON_ACTION_FORBIDDEN"}) do
    frame:RegisterEvent(event)
  end
  frame:SetScript("OnEvent", function(_, event, a, b)
    if event == "AUCTION_CANCELED" then
      if a ~= nil then
        sent[a], checking[a] = nil, nil
      end
    elseif event == "OWNED_AUCTIONS_UPDATED" then
      Report()
    elseif event == "UI_ERROR_MESSAGE" then
      lastError = {at = GetTime(), text = tostring(b or a)}
    else
      lastError = {at = GetTime(), text = string.format("%s blocked %s()", tostring(a), tostring(b))}
    end
  end)

  local receiveEvent = provider.ReceiveEvent
  function provider:ReceiveEvent(eventName, eventData, ...)
    local r = {receiveEvent(self, eventName, eventData, ...)}
    if eventName == events.CancelConfirmed and eventData ~= nil then
      local id, at = eventData, GetTime()
      sent[id] = at
      C_Timer.After(STUCK_SECONDS, function()
        Unstick(self, id, at)
      end)
    end
    return unpack(r)
  end
end

Hook()
HookStuckCancels()
