-- AuctionatorNeutralHouse scan tab: a "Homelab" tab on the auction house with
-- one button that runs Auctionator's replicate full scan, whatever its scan
-- setting says. That scan (C_AuctionHouse.ReplicateItems) is the one ItemData.lua
-- reads to record vendor prices and gear stats for every listed item; Auctionator's
-- Scan button runs its incremental browse scan instead unless "Use alternate
-- slower scan mode by default" is ticked, and a browse scan fills no item data.
--
-- The button calls Auctionator's own full-scan frame, so Auctionator saves the
-- scan's prices as usual (NeutralHouse.lua puts them in the right house's
-- table) and its once-per-15-minutes limit applies. The tab shows when the last
-- replicate scan ran, when the next one may start, and how many listed items
-- still have no item data (the count ItemData.lua saves at login and after
-- each scan).

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local TAB_ID = "AuctionatorNeutralHouse"
local SCAN_LIMIT = 15 * 60 -- seconds between replicate scans (Auctionator's CanInitiate)

local LibAHTab = LibStub and LibStub("LibAHTab-1-0", true)

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

local function ScanFrame()
  return Auctionator.State and Auctionator.State.FullScanFrameRef
end

local function Ago(seconds)
  if seconds < 60 then
    return "under a minute ago"
  elseif seconds < 3600 then
    return string.format("%d min ago", math.floor(seconds / 60))
  end
  return string.format("%.1f h ago", seconds / 3600)
end

-- The status text and whether the button can start a scan now.
local function Status()
  local lines = {}
  local scan = ScanFrame()
  local last = Auctionator.SavedState and Auctionator.SavedState.TimeOfLastReplicateScan
  local now = time()
  local ready = scan ~= nil and scan:CanInitiate()
  if scan and scan.inProgress then
    lines[#lines + 1] = "A full scan is running."
  elseif last == nil then
    lines[#lines + 1] = "No full scan has run on this account yet."
  else
    lines[#lines + 1] = "Last full scan: " .. Ago(now - last) .. "."
    local wait = SCAN_LIMIT - (now - last)
    if not ready and wait > 0 then
      lines[#lines + 1] = string.format("The next one may start in %d:%02d.", math.floor(wait / 60), wait % 60)
    end
  end
  local store = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
  local missing = type(store) == "table" and store.missing
  if type(missing) == "table" and missing.total then
    if missing.count == 0 then
      lines[#lines + 1] = string.format("Item data: all %d items listed on Alliance and Booty Bay have data.", missing.total)
    else
      lines[#lines + 1] = string.format("Item data: %d of %d items listed on Alliance and Booty Bay have no data yet.",
        missing.count, missing.total)
    end
  else
    lines[#lines + 1] = "Item data: no count yet (it is taken at login and after each full scan)."
  end
  if scan == nil then
    lines[#lines + 1] = "Auctionator's full scan is not available."
  end
  return table.concat(lines, "\n"), ready
end

local panel, button, text

local function Refresh()
  local status, ready = Status()
  text:SetText(status)
  if ready then
    button:Enable()
  else
    button:Disable()
  end
end

local function Build()
  panel = CreateFrame("Frame", "AuctionatorNeutralHouseScanTab", AuctionHouseFrame)
  panel:SetPoint("TOPLEFT", AuctionHouseFrame, "TOPLEFT", 20, -80)
  panel:SetPoint("BOTTOMRIGHT", AuctionHouseFrame, "BOTTOMRIGHT", -20, 40)

  button = CreateFrame("Button", nil, panel, "UIPanelButtonTemplate")
  button:SetSize(220, 26)
  button:SetPoint("TOPLEFT", panel, "TOPLEFT", 0, 0)
  button:SetText("Full scan (item data)")
  button:SetScript("OnClick", function()
    local scan = ScanFrame()
    if scan == nil then
      Message("Auctionator's full scan is not available")
      return
    end
    -- InitiateScan checks the 15-minute limit itself and says when not ready.
    scan:InitiateScan()
    Refresh()
  end)

  text = panel:CreateFontString(nil, "ARTWORK", "GameFontHighlight")
  text:SetPoint("TOPLEFT", button, "BOTTOMLEFT", 0, -12)
  text:SetWidth(600)
  text:SetJustifyH("LEFT")

  -- Kept current once a second while the tab is shown.
  local elapsed = 0
  panel:SetScript("OnShow", function()
    elapsed = 0
    Refresh()
  end)
  panel:SetScript("OnUpdate", function(_, dt)
    elapsed = elapsed + dt
    if elapsed >= 1 then
      elapsed = 0
      Refresh()
    end
  end)

  LibAHTab:CreateTab(TAB_ID, panel, "Homelab", "Homelab: full scan for item data")
end

local frame = CreateFrame("Frame")
frame:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_SHOW")
frame:SetScript("OnEvent", function(_, _, panelType)
  if panelType ~= Enum.PlayerInteractionType.Auctioneer then
    return
  end
  if LibAHTab == nil then
    Message("LibAHTab not found; the Homelab tab is off")
    frame:UnregisterAllEvents()
    return
  end
  -- After Auctionator's own tabs, which it adds on this same event.
  C_Timer.After(0, function()
    if AuctionHouseFrame and not LibAHTab:DoesIDExist(TAB_ID) then
      Build()
    end
  end)
end)
