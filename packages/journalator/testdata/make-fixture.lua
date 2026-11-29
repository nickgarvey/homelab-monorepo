-- Writes the test fixtures from synthetic data, encoded by the addon's own
-- LibSerialize and LibDeflate the way Archivist stores Journalator's logs:
--   Journalator.lua               a SavedVariables file with two archive stores
--   Journalator.expected.jsonl    each archive record as `journalator raw` prints it
--   types.txt                     one archive string with every LibSerialize
--                                 type the encoder can produce (types_test.go
--                                 rebuilds the same values)
--
-- Run from this directory with the libs of an installed Journalator:
--   nix run nixpkgs#luajit -- make-fixture.lua \
--     ".../Interface/AddOns/Journalator/Embeds/Archivist/libs"
strmatch = string.match; strsub = string.sub; strbyte = string.byte
strchar = string.char; tinsert = table.insert
wipe = function(t) for k in pairs(t) do t[k] = nil end return t end

local libs = assert(arg[1], "usage: make-fixture.lua <Archivist libs dir>")
dofile(libs .. "/LibStub/LibStub.lua")
dofile(libs .. "/LibDeflate/LibDeflate.lua")
dofile(libs .. "/LibSerialize/LibSerialize.lua")
local LD, LS = LibStub("LibDeflate"), LibStub("LibSerialize")

-- stable = true makes the output reproducible; Archivist itself leaves it off.
local cfg = { errorOnUnserializableType = false, stable = true }
local function archive(...)
  return LD:EncodeForPrint(LD:CompressDeflate(LS:SerializeEx(cfg, ...)))
end

-- JSON as journalator prints it: tables with keys 1..n (or none) are arrays,
-- others objects with sorted keys.
local function json(v)
  local t = type(v)
  if t == "string" then
    return '"' .. v:gsub('[%c"\\]', function(c)
      local m = { ['"'] = '\\"', ['\\'] = '\\\\', ['\n'] = '\\n', ['\t'] = '\\t' }
      return m[c] or string.format("\\u%04x", c:byte())
    end) .. '"'
  elseif t == "number" then
    if v == math.floor(v) and math.abs(v) < 2 ^ 53 then return string.format("%d", v) end
    return string.format("%.17g", v)
  elseif t == "boolean" then
    return tostring(v)
  end
  local n, count = 0, 0
  for _ in pairs(v) do count = count + 1 end
  while v[n + 1] ~= nil do n = n + 1 end
  local out = {}
  if n == count then
    for i = 1, n do out[i] = json(v[i]) end
    return "[" .. table.concat(out, ",") .. "]"
  end
  local keys = {}
  for k in pairs(v) do keys[#keys + 1] = tostring(k) end
  table.sort(keys)
  for _, k in ipairs(keys) do
    local x = v[k]
    if x == nil then x = v[tonumber(k)] end
    out[#out + 1] = json(k) .. ":" .. json(x)
  end
  return "{" .. table.concat(out, ",") .. "}"
end

local src = { character = "Testchar", realm = "TestRealm", faction = "Alliance" }
local function link(id, name, q)
  return ("|cnIQ%d:|Hitem:%d::::::::21:1490:::::::::|h[%s]|h|r"):format(q or 1, id, name)
end
local T = 1790000000

-- Postings, sales and failures that the summary test adds up:
-- Wool Cloth: 20 posted (deposit 120), 10 sold (deposit 60 back), 10 expire
-- (60 lost). Copper Bar: 5 posted (deposit 50), all cancelled (50 lost).
-- Silk Cloth: 2 expire with no posting in the logs.
local current = {
  Version = 15,
  Invoices = {
    { invoiceType = "buyer", itemName = "Linen Cloth", itemLink = link(2589, "Linen Cloth"),
      count = 20, value = 500, deposit = 0, consignment = 0, playerName = "Seller One",
      time = T + 100, source = src },
    { invoiceType = "seller", itemName = "Wool Cloth", itemLink = link(2592, "Wool Cloth"),
      count = 10, value = 1000, deposit = 60, consignment = 50, playerName = "Buyer Two",
      time = T + 300, source = src },
  },
  Posting = {
    { itemName = "Wool Cloth", itemLink = link(2592, "Wool Cloth"), count = 20,
      buyout = 100, deposit = 120, time = T + 200, source = src },
    { itemName = "Copper Bar", itemLink = link(2840, "Copper Bar"), count = 5,
      buyout = 250, deposit = 50, time = T + 210, source = src },
  },
  Failures = {
    { itemName = "Silk Cloth", itemLink = link(4306, "Silk Cloth"), count = 2,
      failedType = "expired", time = T + 50, source = src },
    { itemName = "Copper Bar", itemLink = link(2840, "Copper Bar"), count = 5,
      failedType = "cancelled", time = T + 400, source = src },
    { itemName = "Wool Cloth", itemLink = link(2592, "Wool Cloth"), count = 10,
      failedType = "expired", time = T + 500, source = src },
  },
  Vendoring = {
    { itemName = "Broken Fang", itemLink = link(1234, "Broken Fang", 0), count = 3,
      unitPrice = 12.5, vendorType = "sell", time = T + 600, source = src },
  },
  Taxis = {
    { origin = "Stormwind", target = "Lakeshire", money = 150, time = T + 700, source = src },
  },
  BasicMailSent = {
    { recipient = "Alt Char", subject = "Linen Cloth (20)", sendCost = 30, money = 0, cod = 0, text = "",
      items = { { quantity = 20, itemLink = link(2589, "Linen Cloth") } },
      time = T + 800, source = src },
  },
  Trades = {},
  Questing = {},
}

local older = {
  Version = 15,
  Invoices = {
    { invoiceType = "buyer", itemName = "Linen Cloth", itemLink = link(2589, "Linen Cloth"),
      count = 10, value = 250, deposit = 0, consignment = 0, time = T - 86400, source = src },
  },
  Posting = {},
}

local records = {
  { store = "RawData", name = "Logs-" .. (T - 90000), data = older },
  { store = "SometimesLocked", name = "Logs-" .. T, data = current },
}

local sv = assert(io.open("Journalator.lua", "w"))
sv:write("\nJOURNALATOR_CONFIG = {\n[\"monitor_trades\"] = true,\n[\"default_time_period\"] = 2592000,\n}\n")
sv:write("JOURNALATOR_LOGS = nil\nJOURNALATOR_ARCHIVE = {\n[\"stores\"] = {\n")
local expected = assert(io.open("Journalator.expected.jsonl", "w"))
for _, r in ipairs(records) do
  sv:write(("[%q] = {\n[%q] = {\n[\"timestamp\"] = %d,\n[\"version\"] = 1,\n[\"data\"] = %q,\n},\n},\n")
    :format(r.store, r.name, T + 900, archive(r.data)))
  expected:write(json({ store = r.store, archive = r.name, data = r.data }), "\n")
end
sv:write("[\"ReadOnly\"] = {\n},\n},\n[\"internalVersion\"] = 1,\n}\n")
sv:write(("JOURNALATOR_ARCHIVE_TIMES = {\n%d, -- [1]\n%d, -- [2]\n}\n"):format(T - 90000, T))
sv:close()
expected:close()

-- Every type the encoder writes. The counts pick each width: embedded (<16,
-- or <5 for mixed tables), 8-bit, 16-bit and, where the fixture stays small,
-- 24-bit.
local function seq(n, f)
  local t = {}
  for i = 1, n do t[i] = f(i) end
  return t
end
local function map(n)
  local t = {}
  for i = 1, n do t["k" .. i] = i end
  return t
end
local function mixed(a, m)
  local t = seq(a, function(i) return i end)
  for i = 1, m do t["m" .. i] = -i end
  return t
end
local shared = { shared = true }
local types = {
  ints = { 0, 1, 127, 128, -1, -4095, 4095, 4096, -4096, 65535, 65536, -65536,
           16777215, 16777216, -16777216, 4294967295, 4294967296, -4294967296,
           2 ^ 53, -(2 ^ 53) },
  -- Whole numbers, however large, take the integer path, so floats are
  -- fractional or infinite.
  floats = { 0.5, -0.25, 1.5e-5, math.pi, -1.2345e-300, 1 / 0, -1 / 0, 123456.789 },
  bools = { true, false },
  strings = { "", "ab", "abc", string.rep("s", 15), string.rep("m", 16),
              string.rep("l", 300), string.rep("x", 70000) },
  maps = { small = map(15), m8 = map(20), m16 = map(300) },
  arrays = { small = seq(15, function(i) return i end), a8 = seq(20, function(i) return i end),
             a16 = seq(300, function(i) return i end),
             a24 = seq(70000, function(i) return i % 100 end) },
  mixed = { small = mixed(4, 4), m8 = mixed(10, 10), m16 = mixed(300, 2) },
  -- 300 distinct strings, then each again: refs past 255 need 16 bits.
  strrefs = seq(600, function(i) return ("str%03d"):format((i - 1) % 300) end),
  -- 300 tables, then refs to the first and the last.
  tablerefs = seq(302, function(i) return i end),
  -- An unserializable value inside an array is written as nil.
  holes = { 1, print, 3 },
  -- Keys of every kind.
  keys = { [1.5] = "float", [true] = "bool", [-7] = "negative", [100000] = "big" },
}
for i = 1, 300 do types.tablerefs[i] = { i } end
types.tablerefs[301] = types.tablerefs[1]
types.tablerefs[302] = types.tablerefs[300]
types.shared1, types.shared2 = shared, shared

local f = assert(io.open("types.txt", "w"))
f:write(archive(types, nil, true, -5, "tail"), "\n")
f:close()
