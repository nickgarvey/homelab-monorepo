-- Writes the Auctionator test fixtures from synthetic data, decoded by the
-- addon's own LibCBOR:
--   Auctionator.lua               a SavedVariables file: one realm as a CBOR
--                                 string, one as a plain table, a posting
--                                 history and a vendor price cache
--   Auctionator.expected.jsonl    each item record as LibCBOR decodes it, in
--                                 the shape of `journalator auctionator dump`
--   cbor-types.hex                one CBOR map with every major type, each
--                                 argument width and the indefinite lengths
--   cbor-types.json               that map as LibCBOR decodes it
--
-- CBOR is written by hand here so that it covers what the game's
-- C_EncodingUtil.SerializeCBOR writes (byte strings, not text strings) and
-- what LibCBOR's own encoder never does. The SavedVariables string literals
-- use the escapes WoW writes (\" \\ \n \r \000) and a few more (\t,
-- backslash-newline, \ddd).
--
-- Run from this directory with the LibCBOR of an installed Auctionator:
--   nix run nixpkgs#luajit -- make-auctionator-fixture.lua \
--     ".../Interface/AddOns/Auctionator/Libs/LibCBOR/LibCBOR.lua"
LibStub = nil
local CBOR = dofile(assert(arg[1], "usage: make-auctionator-fixture.lua <LibCBOR.lua>"))

-- head is a CBOR initial byte and argument. width is the argument's size in
-- bytes (0 embeds it in the initial byte); without one, the smallest.
local function head(major, n, width)
  if not width then
    width = n < 24 and 0 or n < 2 ^ 8 and 1 or n < 2 ^ 16 and 2 or n < 2 ^ 32 and 4 or 8
  end
  local info = ({ [0] = n, [1] = 24, [2] = 25, [4] = 26, [8] = 27 })[width]
  local out = { string.char(major * 32 + info) }
  for i = width - 1, 0, -1 do
    out[#out + 1] = string.char(math.floor(n / 256 ^ i) % 256)
  end
  return table.concat(out)
end
local function uint(n, w) return head(0, n, w) end
local function neg(n, w) return head(1, -1 - n, w) end
local function bytes(s, w) return head(2, #s, w) .. s end
local function text(s, w) return head(3, #s, w) .. s end
local function map(pairs_)
  local out = { head(5, #pairs_ / 2) }
  for _, x in ipairs(pairs_) do out[#out + 1] = x end
  return table.concat(out)
end
local function imap(pairs_) return "\191" .. table.concat(pairs_) .. "\255" end
local function hex(s) return (s:gsub(".", function(c) return ("%02x"):format(c:byte()) end)) end
local function fromhex(h) return (h:gsub("..", function(x) return string.char(tonumber(x, 16)) end)) end

-- JSON as journalator prints it: tables with keys 1..n (or none) are
-- arrays, others objects; infinities are strings.
local function json(v)
  local t = type(v)
  if t == "string" then
    return '"' .. v:gsub('[%c"\\]', function(c)
      local m = { ['"'] = '\\"', ['\\'] = '\\\\', ['\n'] = '\\n', ['\t'] = '\\t' }
      return m[c] or string.format("\\u%04x", c:byte())
    end) .. '"'
  elseif t == "number" then
    if v == math.huge then return '"Infinity"' end
    if v == -math.huge then return '"-Infinity"' end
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
  for k in pairs(v) do keys[#keys + 1] = k end
  table.sort(keys, function(a, b) return tostring(a) < tostring(b) end)
  for _, k in ipairs(keys) do
    out[#out + 1] = json(tostring(k)) .. ":" .. json(v[k])
  end
  return "{" .. table.concat(out, ",") .. "}"
end

-- Every major type and width.
local types = map({
  text("u0"), uint(5), text("u8"), uint(200), text("u16"), uint(0x1234),
  text("u32"), uint(0x12345678), text("u64"), uint(2 ^ 40 + 3),
  text("u8_small"), uint(7, 1), -- a small value in a wider form
  text("n0"), neg(-5), text("n8"), neg(-200), text("n16"), neg(-0x1235),
  text("n32"), neg(-0x12345679), text("n64"), neg(-(2 ^ 40 + 4)),
  text("bytes"), bytes("2524"), text("bytes8"), bytes(string.rep("b", 30)),
  text("bytes16"), bytes(string.rep("c", 300)),
  text("text"), text("\195\169"), text("text16"), text(string.rep("t", 300), 2),
  text("ibytes"), "\95" .. bytes("ab") .. bytes("c") .. "\255",
  text("itext"), "\127" .. text("x") .. text("yz") .. "\255",
  text("array"), head(4, 3) .. uint(1) .. text("two") .. map({ bytes("a"), uint(1) }),
  text("array_null"), head(4, 3) .. uint(1) .. "\246" .. uint(3),
  text("iarray"), "\159" .. uint(1) .. uint(2) .. "\255",
  text("imap"), imap({ text("k"), uint(1), bytes("j"), neg(-2) }),
  text("intkeys"), map({ uint(1), text("one"), neg(-1), text("minus one") }),
  text("empty_array"), "\128", text("empty_map"), "\160",
  text("tag"), "\193" .. uint(1795000000, 4),
  text("false"), "\244", text("true"), "\245", text("null"), "\246",
  text("undefined"), "\247", text("simple"), "\248\32",
  text("half"), "\249\62\0", text("half_whole"), "\249\104\0", text("half_inf"), "\249\124\0",
  text("single"), "\250\190\128\0\0", text("double"), fromhex("fb3fb999999999999a"),
})
local f = assert(io.open("cbor-types.hex", "w"))
f:write(hex(types), "\n")
f:close()
f = assert(io.open("cbor-types.json", "w"))
f:write(json(CBOR.decode(types)), "\n")
f:close()

-- A realm as the game writes it: byte strings for every string.
local function rec(m, a, h, l)
  local function days(t)
    if t == nil then return "\128" end
    local out = {}
    for _, d in ipairs(t) do
      out[#out + 1] = bytes(d[1])
      out[#out + 1] = d[2]
    end
    return map(out)
  end
  return map({ bytes("a"), days(a), bytes("l"), days(l), bytes("m"), m, bytes("h"), days(h) })
end
local alliance = map({
  bytes("10560"), rec(uint(2394), { { "2524", uint(818) }, { "2522", uint(408) } },
    { { "2524", uint(2394) }, { "2522", uint(3554) } }, { { "2522", uint(2765) } }),
  -- 10, 13, 34, 92 and 0 put \n, \r, ", \ and NUL bytes in the string.
  bytes("9061"), rec(uint(34), { { "2524", uint(10) }, { "2523", uint(13) }, { "2522", uint(0) } },
    { { "2524", uint(34) }, { "2523", uint(92) } }, nil),
  bytes("gr:15520:of Nature Protection"), imap({
    bytes("m"), "\249\104\0", -- 2048 as a half float
    bytes("h"), map({ bytes("2524"), "\250\69\83\208\0" }), -- 3389 as a single float
    bytes("a"), map({ bytes("2524"), uint(2) }), bytes("l"), "\128" }),
  bytes("p:39"), rec(uint(100000), { { "2524", uint(1) } }, { { "2524", uint(100000) } }, nil),
  bytes("g:12345:200"), rec(uint(2 ^ 33), { { "2523", uint(3) } }, { { "2523", uint(2 ^ 33) } },
    { { "2523", uint(2 ^ 32 + 1) } }),
  -- LibCBOR's own encoding: text strings and number day keys.
  bytes("1082"), CBOR:Serialize({ m = 5, a = { [2524] = 7 }, h = { [2524] = 5, [2523] = 6 }, l = { [2523] = 4 } }),
  -- An item left as a CBOR string of its own.
  bytes("7777"), bytes(CBOR:Serialize({ m = 99, a = { ["2524"] = 1 }, h = { ["2524"] = 99 }, l = {} })),
  bytes("version"), uint(2),
})

-- A realm as Auctionator 358 writes it at logout (PartsSerialize): a table of
-- CBOR maps of up to 10,000 keys each, plus serialized = true. Forever
-- suffix keys hold an index into Auctionator.Utilities.SuffixLabels
-- (28 = "of Nature Protection", 1 and 14 are both "of Intellect"), and the
-- realm carries suffixes = true. The third part is a nested parts table,
-- which DeserializeParts also accepts.
local parts = {
  map({
    bytes("10560"), rec(uint(2500), { { "2526", uint(5) } }, { { "2526", uint(2500) } }, nil),
    bytes("gr:15520:28"), rec(uint(4100), { { "2526", uint(1) } }, { { "2526", uint(4100) } }, nil),
    bytes("suffixes"), "\245",
  }),
  map({
    bytes("gr:4562:14"), rec(uint(900), { { "2525", uint(2) } }, { { "2525", uint(950) } },
      { { "2525", uint(900) } }),
    bytes("gr:4562:99"), rec(uint(10), { { "2525", uint(1) } }, { { "2525", uint(10) } }, nil),
    bytes("version"), uint(2),
  }),
}
local nested = map({
  bytes("2589"), rec(uint(480), { { "2526", uint(11) } }, { { "2526", uint(480) } }, nil),
})

-- A Lua string literal with WoW's escapes, and a few others.
local function quote(s)
  local nl = 0
  return '"' .. s:gsub("[%z\1-\31\"\\\127]", function(c)
    if c == '"' then return '\\"' end
    if c == "\\" then return "\\\\" end
    if c == "\r" then return "\\r" end
    if c == "\t" then return "\\t" end
    if c == "\n" then
      nl = nl + 1
      return nl % 2 == 1 and "\\n" or "\\\n"
    end
    if c == "\0" then return "\\000" end
    return ("\\%03d"):format(c:byte())
  end) .. '"'
end

local T = 1795900000
local horde_item = CBOR:Serialize({ m = 1200, a = { ["2524"] = 3 }, h = { ["2524"] = 1300 }, l = { ["2524"] = 1200 } })
local sv = table.concat({
  "\r\nAUCTIONATOR_CONFIG = {\r\n[\"price_history_days\"] = 21,\r\n}\r\n",
  "AUCTIONATOR_PRICE_DATABASE = {\r\n",
  "[\"__dbversion\"] = 8,\r\n",
  "[\"Test Alliance\"] = ", quote(alliance), ",\r\n",
  "[\"Test Horde\"] = {\n",
  "[\"version\"] = 2,\n",
  "[\"2589\"] = {\n[\"m\"] = 500,\n[\"h\"] = {\n[\"2524\"] = 600,\n[\"2523\"] = 550,\n},\n",
  "[\"l\"] = {\n[\"2524\"] = 500,\n},\n[\"a\"] = {\n[\"2524\"] = 20,\n},\n},\n",
  "[\"4306\"] = ", quote(horde_item), ",\n",
  "},\r\n",
  "[\"Test Parts\"] = {\n",
  quote(parts[1]), ", -- [1]\n",
  quote(parts[2]), ", -- [2]\n",
  "{\n", quote(nested), ", -- [1]\n[\"serialized\"] = true,\n}, -- [3]\n",
  "[\"serialized\"] = true,\n",
  "},\r\n",
  -- Parts whose one part is a plain table, as a realm Auctionator has not
  -- re-serialized can be saved.
  "[\"Test Plain Parts\"] = {\n{\n",
  "[\"gr:15502:of the Monkey\"] = {\n[\"m\"] = 7000,\n[\"h\"] = {\n[\"2524\"] = 7000,\n},\n",
  "[\"l\"] = {\n},\n[\"a\"] = {\n[\"2524\"] = 1,\n},\n},\n",
  "}, -- [1]\n[\"serialized\"] = true,\n},\r\n",
  "}\r\n",
  "AUCTIONATOR_POSTING_HISTORY = {\n[\"__dbversion\"] = 1,\n",
  "[\"10560\"] = {\n{\n[\"price\"] = 2500,\n[\"quantity\"] = 4,\n[\"time\"] = ", T, ",\n}, -- [1]\n",
  "{\n[\"price\"] = 2400,\n[\"bidPrice\"] = 2000,\n[\"quantity\"] = 2,\n[\"time\"] = ", T + 100, ",\n}, -- [2]\n},\n",
  "[\"gr:15520:of Nature Protection\"] = {\n{\n[\"price\"] = 4000,\n[\"quantity\"] = 1,\n[\"time\"] = ", T + 50, ",\n},\n},\n",
  "}\n",
  "AUCTIONATOR_VENDOR_PRICE_CACHE = {\n[\"__dbversion\"] = 1,\n[\"2589\"] = 13,\n[\"159\"] = 4.6,\n}\n",
})
f = assert(io.open("Auctionator.lua", "w"))
f:write(sv)
f:close()

-- Read the file back as WoW would and decode it as Auctionator does.
dofile("Auctionator.lua")
assert(AUCTIONATOR_PRICE_DATABASE["Test Alliance"] == alliance, "string literal does not round-trip")
local lines = {}
for realm, blob in pairs(AUCTIONATOR_PRICE_DATABASE) do
  if realm ~= "__dbversion" then
    -- Auctionator's DeserializeParts.
    local function deserializeParts(raw)
      local result, i = {}, 1
      while raw[i] do
        local data
        if type(raw[i]) == "table" and (raw[i].serialized or type(raw[1]) == "string") then
          data = deserializeParts(raw[i])
        elseif type(raw[i]) == "table" then
          data = raw[i]
        else
          data = CBOR:Deserialize(raw[i])
        end
        for k, v in pairs(data) do result[k] = v end
        i = i + 1
      end
      return result
    end
    local db = type(blob) == "string" and CBOR:Deserialize(blob)
      or blob.serialized and deserializeParts(blob) or blob
    for k, v in pairs(db) do
      if type(v) == "string" then v = CBOR:Deserialize(v) end
      if type(v) == "table" then
        local function days(t)
          local out = {}
          for d, x in pairs(t or {}) do out[tostring(d)] = x end
          return out
        end
        local out = { realm = realm, key = k, m = v.m }
        local line = json(out):sub(1, -2)
        for _, field in ipairs({ "a", "h", "l" }) do
          local d = days(v[field])
          local s = next(d) and json(d) or "{}"
          line = line .. ',"' .. field .. '":' .. s
        end
        lines[#lines + 1] = line .. "}"
      end
    end
  end
end
table.sort(lines)
f = assert(io.open("Auctionator.expected.jsonl", "w"))
f:write(table.concat(lines, "\n"), "\n")
f:close()
