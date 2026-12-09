-- AuctionatorNeutralHouse cancel advice: in Auctionator's Cancelling tab,
-- highlights the rows of the auctions the homelab says to cancel now and
-- post again, and adds a "Cancel?" column saying what to do after: "Reprice
-- <price>" (post again under ours), "Repost" (post again at our price: the
-- newest listing at a price sells first), "To <house>" (move it) or "Stop". A
-- click on a highlighted row cancels it, as on any row.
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
  if c.action == "reprice" then
    return "Reprice " .. Money(c.price)
  elseif c.action == "repost" then
    return "Repost"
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

Hook()
