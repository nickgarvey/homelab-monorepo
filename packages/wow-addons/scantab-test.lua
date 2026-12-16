-- Runs AuctionatorNeutralHouse/ScanTab.lua under stubs of the WoW API, LibAHTab
-- and Auctionator's full-scan frame, and checks: the Homelab tab is made once,
-- after Auctionator's own tabs; its button starts Auctionator's replicate scan
-- whatever Auctionator's scan setting; the button is disabled within 15
-- minutes of the last scan; the status names the item data still missing.
--
--   lua scantab-test.lua <AuctionatorNeutralHouse/ScanTab.lua>
--
-- Exits non-zero after the checks if any failed, naming them.

local file = assert(arg[1], "usage: scantab-test.lua SCANTAB_LUA")

local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

local clock = 1800000000
function time() return clock end

local timers = {}
C_Timer = {After = function(_, fn) timers[#timers + 1] = fn end}
local function runTimers()
  local t = timers
  timers = {}
  for _, fn in ipairs(t) do fn() end
end

local fontStrings = {}
local function newObject()
  local o = {_scripts = {}, _events = {}, _enabled = true, _shown = true}
  function o:SetScript(name, fn) self._scripts[name] = fn end
  function o:RegisterEvent(e) self._events[e] = true end
  function o:UnregisterAllEvents() self._events = {} end
  function o:SetPoint() end
  function o:SetSize() end
  function o:SetWidth() end
  function o:SetJustifyH() end
  function o:SetText(t) self._text = t end
  function o:Enable() self._enabled = true end
  function o:Disable() self._enabled = false end
  function o:Hide() self._shown = false end
  function o:Show() self._shown = true; if self._scripts.OnShow then self._scripts.OnShow(self) end end
  function o:IsObjectType(t) return t == "Frame" end
  function o:CreateFontString() local s = newObject(); fontStrings[#fontStrings + 1] = s; return s end
  return o
end

local frames = {}
function CreateFrame(kind, name, parent, template)
  local f = newObject()
  f.kind, f.template = kind, template
  frames[#frames + 1] = f
  return f
end
local function fire(event, ...)
  for _, f in ipairs(frames) do
    if f._events[event] and f._scripts.OnEvent then f._scripts.OnEvent(f, event, ...) end
  end
end

Enum = {PlayerInteractionType = {Auctioneer = 21, Merchant = 5}}
AuctionHouseFrame = newObject()

local tabs, order = {}, {}
local lib = {}
function lib:DoesIDExist(id) return tabs[id] ~= nil end
function lib:CreateTab(id, attached, label, header)
  assert(not tabs[id], "tab id exists")
  attached:Hide()
  tabs[id] = {frame = attached, label = label, header = header}
  order[#order + 1] = id
end
function LibStub(name, silent)
  if name == "LibAHTab-1-0" then return lib end
  if not silent then error("no " .. name) end
end

local messages = {}
local scans = 0
local scanFrame = {inProgress = false}
function scanFrame:CanInitiate()
  local last = Auctionator.SavedState.TimeOfLastReplicateScan
  return (last ~= nil and time() - last > 60 * 15 and not self.inProgress) or last == nil
end
function scanFrame:InitiateScan()
  if self:CanInitiate() then
    scans = scans + 1
    Auctionator.SavedState.TimeOfLastReplicateScan = time()
    self.inProgress = true
  else
    messages[#messages + 1] = "next scan message"
  end
end

Auctionator = {
  Constants = {IsForever = true},
  Utilities = {Message = function(m) messages[#messages + 1] = m end},
  SavedState = {TimeOfLastReplicateScan = clock - 3600},
  State = {},
  -- Auctionator's own setting says the incremental (browse) scan.
  Config = {Get = function() return false end, Options = {REPLICATE_SCAN = "replicate_scan_3"}},
}
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = {missing = {at = clock - 60, total = 29116, count = 29091, failed = 0}}

dofile(file)

fire("PLAYER_INTERACTION_MANAGER_FRAME_SHOW", Enum.PlayerInteractionType.Merchant)
runTimers()
check(next(tabs) == nil, "no tab at a merchant")

-- Auctionator adds its tabs on the same event; ours waits a frame.
fire("PLAYER_INTERACTION_MANAGER_FRAME_SHOW", Enum.PlayerInteractionType.Auctioneer)
lib:CreateTab("AuctionatorTabs_Shopping", newObject(), "Shopping")
Auctionator.State.FullScanFrameRef = scanFrame
runTimers()
local tab = tabs.AuctionatorNeutralHouse
check(tab ~= nil and tab.label == "Homelab", "Homelab tab made at the auctioneer")
check(order[#order] == "AuctionatorNeutralHouse", "after Auctionator's tabs")
check(tab and tab.frame._shown == false, "tab hidden until chosen")

fire("PLAYER_INTERACTION_MANAGER_FRAME_SHOW", Enum.PlayerInteractionType.Auctioneer)
runTimers()
check(#order == 2, "second visit makes no second tab")

-- The panel's button and status text.
local button
for _, f in ipairs(frames) do
  if f.template == "UIPanelButtonTemplate" then button = f end
end
local text = fontStrings[#fontStrings]
tab.frame:Show()
check(button ~= nil and button._enabled, "button enabled an hour after the last scan")
check(text._text:find("29091 of 29116 items", 1, true) ~= nil, "status counts items without data")
check(text._text:find("Last full scan: 1.0 h ago.", 1, true) ~= nil, "status says when the last scan ran")

button._scripts.OnClick(button)
check(scans == 1, "button starts Auctionator's replicate scan despite its browse-scan setting")
check(button._enabled == false, "button disabled while the scan runs")
check(text._text:find("A full scan is running.", 1, true) ~= nil, "status says a scan is running")

scanFrame.inProgress = false
clock = clock + 5 * 60
tab.frame._scripts.OnUpdate(tab.frame, 1)
check(button._enabled == false, "button disabled 5 minutes after a scan")
check(text._text:find("next one may start in 10:00", 1, true) ~= nil, "status says when the next may start")
button._scripts.OnClick(button)
check(scans == 1, "no second scan within 15 minutes")

clock = clock + 11 * 60
tab.frame._scripts.OnUpdate(tab.frame, 1)
check(button._enabled == true, "button enabled again after 15 minutes")

if failures > 0 then
  print(failures .. " check(s) failed")
  os.exit(1)
end
