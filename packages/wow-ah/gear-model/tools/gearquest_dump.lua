-- usage: lua gq_dump.lua <Data.ItemStats.generated.lua> <out_stats.jsonl> <out_rolls.jsonl>
_G.GearQuest = {}
dofile(arg[1])
local D = GearQuest.Data
local function enc(v)
  if type(v) == "string" then return '"' .. v:gsub('\\','\\\\'):gsub('"','\\"') .. '"' end
  return tostring(v)
end
local function obj(t, extra)
  local parts = {}
  for k, v in pairs(extra) do parts[#parts+1] = '"' .. k .. '":' .. enc(v) end
  local st = {}
  for k, v in pairs(t) do
    if k == "kind" or k == "n" or k == "r" or k == "c" or k == "id" or k == "apVs" then parts[#parts+1] = '"' .. k .. '":' .. enc(v)
    elseif type(v) == "number" then st[#st+1] = '"' .. k .. '":' .. enc(v)
    else parts[#parts+1] = '"' .. k .. '":' .. enc(tostring(v)) end
  end
  parts[#parts+1] = '"stats":{' .. table.concat(st, ",") .. '}'
  return "{" .. table.concat(parts, ",") .. "}"
end
local f = io.open(arg[2], "w")
for id, t in pairs(D.itemStats) do f:write(obj(t, {item_id = id}), "\n") end
f:close()
f = io.open(arg[3], "w")
for id, rolls in pairs(D.itemRolls or {}) do
  for i, t in ipairs(rolls) do f:write(obj(t, {item_id = id, roll = i}), "\n") end
end
f:close()
