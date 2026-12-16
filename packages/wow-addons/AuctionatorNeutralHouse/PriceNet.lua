-- AuctionatorNeutralHouse price network: the forward pass of the gear price
-- network that AuctionatorNeutralHouse_PriceNet carries
-- (AUCTIONATOR_NEUTRAL_HOUSE_PRICENET, written by packages/wow-ah/gear-model
-- nn/addonnet.py, whose docstring gives the layout). Plain Lua with no game
-- API, so `wow-addons price-net` runs the same code to check a network
-- before installing it. Estimate.lua builds the inputs and shows the result.
--
--   ns.PriceNetForward(net, num, cats) -> {log copper per house, in net.houses order}
--     num: the raw numbers in net.numeric order; cats: one string per net.cats
--   ns.PriceNetCheck(net) -> ok, worst difference from the network's own test vectors

local _, ns = ...
ns = ns or {}

local exp, sqrt = math.exp, math.sqrt
local LN_EPS = 1e-5

-- The chunked arrays of a matrix as one flat array, made once per network.
local function Flat(chunks)
  local out, n = {}, 0
  for _, chunk in ipairs(chunks) do
    for i = 1, #chunk do
      n = n + 1
      out[n] = chunk[i]
    end
  end
  return out
end

local prepared = setmetatable({}, {__mode = "k"})

local function Prepare(net)
  local p = prepared[net]
  if p then
    return p
  end
  p = {width = net.width, nOut = #net.houses, cats = {}, blocks = {}}
  p.inW, p.inB = Flat(net.inW), Flat(net.inB)
  p.lnG, p.lnB = Flat(net.lnG), Flat(net.lnB)
  p.outW, p.outB = Flat(net.outW), Flat(net.outB)
  p.nIn = #net.numeric
  for _, c in ipairs(net.cats) do
    table.insert(p.cats, {dim = c.dim, vocab = c.vocab, emb = Flat(c.emb)})
    p.nIn = p.nIn + c.dim
  end
  for _, b in ipairs(net.blocks) do
    table.insert(p.blocks, {lnG = Flat(b.lnG), lnB = Flat(b.lnB), W1 = Flat(b.W1), b1 = Flat(b.b1),
      W2 = Flat(b.W2), b2 = Flat(b.b2)})
  end
  -- buffers reused by every call
  p.x, p.h, p.z, p.u = {}, {}, {}, {}
  prepared[net] = p
  return p
end

local function LayerNorm(src, dst, n, g, b)
  local mean = 0
  for i = 1, n do
    mean = mean + src[i]
  end
  mean = mean / n
  local var = 0
  for i = 1, n do
    local d = src[i] - mean
    var = var + d * d
  end
  local inv = 1 / sqrt(var / n + LN_EPS)
  for i = 1, n do
    dst[i] = (src[i] - mean) * inv * g[i] + b[i]
  end
end

-- y[j] = bias[j] + sum_i W[(j-1)*nIn + i] * x[i], for j = 1..nOut
local function Linear(W, bias, x, nIn, y, nOut)
  for j = 1, nOut do
    local s, base = bias[j], (j - 1) * nIn
    for i = 1, nIn do
      s = s + W[base + i] * x[i]
    end
    y[j] = s
  end
end

function ns.PriceNetForward(net, num, cats)
  local p = Prepare(net)
  local x, h, z, u, W = p.x, p.h, p.z, p.u, p.width
  local n = 0
  for i = 1, #net.numeric do
    local v = ((num[i] or 0) - net.mu[i]) / net.sd[i]
    if v ~= v then
      v = 0
    elseif v > 8 then
      v = 8
    elseif v < -8 then
      v = -8
    end
    n = n + 1
    x[n] = v
  end
  for j, c in ipairs(p.cats) do
    local row = c.vocab[cats[j]] or 0
    local base = row * c.dim
    for k = 1, c.dim do
      n = n + 1
      x[n] = c.emb[base + k]
    end
  end
  Linear(p.inW, p.inB, x, p.nIn, h, W)
  for _, b in ipairs(p.blocks) do
    LayerNorm(h, z, W, b.lnG, b.lnB)
    Linear(b.W1, b.b1, z, W, u, 2 * W)
    for k = 1, 2 * W do
      local v = u[k]
      u[k] = v / (1 + exp(-v))
    end
    -- h = h + W2 u + b2, with z as scratch
    Linear(b.W2, b.b2, u, 2 * W, z, W)
    for j = 1, W do
      h[j] = h[j] + z[j]
    end
  end
  LayerNorm(h, z, W, p.lnG, p.lnB)
  local out = {}
  Linear(p.outW, p.outB, z, W, out, p.nOut)
  for o = 1, p.nOut do
    out[o] = out[o] + net.ymu[o]
  end
  return out
end

-- Whether this Lua gives what torch gave on the network's test vectors.
function ns.PriceNetCheck(net, tolerance)
  tolerance = tolerance or 1e-3
  local worst = 0
  if type(net) ~= "table" or type(net.tests) ~= "table" or #net.tests == 0 then
    return false, math.huge
  end
  for _, t in ipairs(net.tests) do
    local out = ns.PriceNetForward(net, t.num, t.cats)
    for o = 1, #t.out do
      local d = math.abs(out[o] - t.out[o])
      if not (d <= worst) then
        worst = d
      end
    end
  end
  return worst <= tolerance, worst
end

return ns
