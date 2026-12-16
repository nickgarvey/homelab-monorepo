# wow-addons: snapshots of talos's WoW Forever addons, our AuctionatorNeutralHouse
# addon (neutral-house prices, a Deposit column and the cancel advice in the
# Cancelling tab, buy lists as Auctionator shopping lists), its compatibility
# check against an Auctionator version (`nix run .#wow-addons -- check`), the
# collector-price data addon its tooltips read
# (`collector-data`, hourly from modules/desktop/wow/addon-data.nix),
# the buy-list data addon (`buy-list`, written from the wow-trading skill), the
# advice data addon (`advice`, written by wow-trade advice), the bargain table
# (`values`, written by wow-trade values), the gear price network for the
# Estimate tooltip line (`price-net`, from the gear model) and the bargain lists read back
# (`bargains`).
# Home-manager installs our addon on talos (modules/desktop/wow/addons.nix).
# Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  inherit (pkgs) lib;

  # The addon and the tests, as installed and run.
  share = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./AuctionatorNeutralHouse
      ./compat-test.lua
      ./unit-test.lua
      ./deposit-test.lua
      ./cancel-test.lua
      ./buylist-test.lua
      ./bargains-test.lua
      ./advice-test.lua
      ./prefetch-test.lua
      ./planbar-test.lua
      ./mailopen-test.lua
      ./itemdata-test.lua
      ./holdings-test.lua
      ./scantab-test.lua
      ./estimate-test.lua
      ./estimate-fixture.lua
      ./s3-setup.sql
    ];
  };

  package = pkgs.writeShellApplication {
    name = "wow-addons";
    runtimeInputs = with pkgs; [ coreutils diffutils findutils gnugrep gnused gawk procps lua5_1 duckdb ];
    runtimeEnv.WOW_ADDONS_SHARE = "${share}";
    text = builtins.readFile ./wow-addons.bash;
  };
in
{
  inherit package;

  # Our addon against fake Auctionator mixins (compat-test.lua needs
  # Auctionator's own code, which isn't in the repo, so `check` runs it on
  # talos), and collector-data against tiny local snapshots.
  tests = pkgs.runCommand "wow-addons-tests" { nativeBuildInputs = [ pkgs.lua5_1 pkgs.duckdb ]; } ''
    lua ${share}/unit-test.lua ${share}/AuctionatorNeutralHouse/NeutralHouse.lua
    lua ${share}/unit-test.lua ${share}/AuctionatorNeutralHouse/NeutralHouse.lua missing
    for v in "" missing no-created-event; do
      lua ${share}/deposit-test.lua ${share}/AuctionatorNeutralHouse/Deposits.lua $v
    done
    lua ${share}/cancel-test.lua ${share}/AuctionatorNeutralHouse/Cancel.lua
    lua ${share}/cancel-test.lua ${share}/AuctionatorNeutralHouse/Cancel.lua missing
    lua ${share}/buylist-test.lua ${share}/AuctionatorNeutralHouse/BuyList.lua
    lua ${share}/bargains-test.lua ${share}/AuctionatorNeutralHouse/Bargains.lua
    lua ${share}/advice-test.lua ${share}/AuctionatorNeutralHouse/Advice.lua
    lua ${share}/prefetch-test.lua ${share}/AuctionatorNeutralHouse/Prefetch.lua
    lua ${share}/planbar-test.lua ${share}/AuctionatorNeutralHouse/PlanBar.lua
    lua ${share}/mailopen-test.lua ${share}/AuctionatorNeutralHouse/MailOpen.lua
    lua ${share}/itemdata-test.lua ${share}/AuctionatorNeutralHouse/ItemData.lua
    lua ${share}/holdings-test.lua ${share}/AuctionatorNeutralHouse/Holdings.lua
    lua ${share}/holdings-test.lua ${share}/AuctionatorNeutralHouse/Holdings.lua missing
    lua ${share}/scantab-test.lua ${share}/AuctionatorNeutralHouse/ScanTab.lua
    lua ${share}/estimate-test.lua ${share}/AuctionatorNeutralHouse ${share}/estimate-fixture.lua
    luac -p ${share}/AuctionatorNeutralHouse/*.lua ${share}/compat-test.lua ${share}/holdings-test.lua

    # Two houses; 110 has an older and a newer commodities snapshot (only the
    # newer counts) and an auctions one; 116 only auctions.
    root=$TMPDIR/wowah
    d110=$root/listings/house=110/date=2026-11-30
    d116=$root/listings/house=116/date=2026-11-30
    mkdir -p $d110 $d116 $TMPDIR/wow/Interface/AddOns
    snap() { duckdb -c "COPY (SELECT * FROM (VALUES $2) t(item_id, quantity, unit_price, bonus_lists)) TO '$1' (FORMAT parquet)"; }
    snap $d110/commodities-20261130T001000Z.parquet "(10620, 1, 999::BIGINT, []::INTEGER[])"
    snap $d110/commodities-20261130T002645Z.parquet "(10620, 3, 1500::BIGINT, []::INTEGER[]), (10620, 2, 1400, []), (2589, 10, NULL, [])"
    # 9849 in two suffixes: each keeps its own lowest price
    snap $d110/auctions-20261130T002645Z.parquet "(15520, 1, 70000::BIGINT, []::INTEGER[]), (9849, 1, 30000, [12761]), (9849, 1, 2400, [12719]), (9849, 1, 2500, [12719])"
    snap $d116/auctions-20261130T002611Z.parquet "(10620, 4, 2970::BIGINT, []::INTEGER[])"

    run() { WOW_DIR=$TMPDIR/wow WOWAH_ROOT=$root WOW_DATES=2026-11-30 ${lib.getExe package} collector-data --out $TMPDIR/out; }
    run
    t110=$(date -u -d '20261130 00:26:45' +%s)
    t116=$(date -u -d '20261130 00:26:11' +%s)
    lua -e "
      dofile('$TMPDIR/out/Data.lua')
      local h = AUCTIONATOR_NEUTRAL_HOUSE_DATA.houses
      assert(h[110].time == $t110 and h[116].time == $t116, 'snapshot times')
      assert(h[110].items[10620][1] == 1400 and h[110].items[10620][2] == 5, 'lowest price, units of the newest snapshot')
      assert(h[110].items[15520][1] == 70000, 'auctions snapshot read too')
      assert(h[110].items[2589] == nil, 'no buyout, no entry')
      assert(h[110].items['9849:12761'][1] == 30000, 'suffix 12761')
      assert(h[110].items['9849:12719'][1] == 2400 and h[110].items['9849:12719'][2] == 2, 'suffix 12719')
      assert(h[110].items[9849] == nil, 'suffixed gear has no plain entry')
      assert(h[116].items[10620][1] == 2970 and h[116].items[10620][2] == 4, 'house 116')
    "
    test -f $TMPDIR/out/AuctionatorNeutralHouse_Data.toc
    run | grep -q '^unchanged'

    # buy-list: a TSV with a comment, three items (one with houses and a key)
    # and a blank line; a bad file leaves the old list in place.
    printf '# id\tname\tqty\tmax\tlist\n5996\tDraught of Water Breathing\t26\t629\t1350\n249409\tCerulean Dye\t7\t10849\t0\n7448\tSentinel Girdle of Agility\t1\t9877\t14082\t110\t116\t7448:12728\n\n' > $TMPDIR/buy.tsv
    bl() { WOW_DIR=$TMPDIR/wow ${lib.getExe package} buy-list "$@"; }
    bl $TMPDIR/buy.tsv --name "Test carry" --out $TMPDIR/bl
    lua -e "
      dofile('$TMPDIR/bl/BuyList.lua')
      local l = AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST
      assert(l.name == 'Test carry' and l.generated > 0, 'name, stamp')
      assert(#l.items == 3, 'three items')
      local i = l.items[1]
      assert(i.id == 5996 and i.name == 'Draught of Water Breathing' and i.qty == 26 and i.max == 629 and i.list == 1350, 'fields')
      assert(i.key == nil, 'no key')
      local g = l.items[3]
      assert(g.key == '7448:12728' and g.buy == 116 and g.house == 110, 'key and houses')
    "
    test -f $TMPDIR/bl/AuctionatorNeutralHouse_BuyList.toc
    bl status $TMPDIR/bl | grep -q '^Test carry: 3 items'
    printf '5996\tBad\t0\t629\t0\n' > $TMPDIR/bad.tsv
    if bl $TMPDIR/bad.tsv --out $TMPDIR/bl; then echo "bad buy list accepted"; exit 1; fi
    printf '5996\tWrong key\t1\t629\t0\t116\t110\t5997:12\n' > $TMPDIR/bad.tsv
    if bl $TMPDIR/bad.tsv --out $TMPDIR/bl; then echo "another item's key accepted"; exit 1; fi
    grep -q 'Test carry' $TMPDIR/bl/BuyList.lua
    test ! -e $TMPDIR/bl/BuyList.lua.new
    bl clear $TMPDIR/bl
    test ! -e $TMPDIR/bl

    # advice: a stop, two list lines (one with its key's bonus ids) and a hold at a 2h interval; a bad action or house
    # leaves the old advice in place; an empty file is valid advice.
    printf '# id\tname\taction\thouse\tprice\texpiries\ttarget\tvendor\n12810\tEnchanted Leather\tstop\t116\t0\t0\t0\t1000\n250980\tSpellblasting\tlist\t116\t73366\t1\t40100\t0\n10147\tMighty Armsplints of the Prophet\tlist\t110\t24061\t1\t26734\t2063\t12749\t1\n2589\tLinen Cloth\thold\t116\t10\t0\t0\t3\n' > $TMPDIR/advice.tsv
    adv() { WOW_DIR=$TMPDIR/wow ${lib.getExe package} advice "$@"; }
    adv $TMPDIR/advice.tsv --interval 2 --out $TMPDIR/adv
    lua -e "
      dofile('$TMPDIR/adv/Advice.lua')
      local a = AUCTIONATOR_NEUTRAL_HOUSE_ADVICE
      assert(a.generated > 0 and a.interval_h == 2, 'stamp, interval')
      assert(#a.items == 4, 'four items')
      assert(a.items[4].action == 'hold', 'hold action')
      local s, l = a.items[1], a.items[2]
      assert(s.id == 12810 and s.action == 'stop' and s.house == 116 and s.vendor == 1000, 'stop fields')
      assert(l.action == 'list' and l.price == 73366 and l.expiries == 1 and l.target == 40100, 'list fields')
      assert(#l.bonus == 0 and a.items[3].bonus == '12749', 'bonus ids')
      assert(a.items[3].probe == true and l.probe == false, 'probe flag')
    "
    test -f $TMPDIR/adv/AuctionatorNeutralHouse_Advice.toc
    adv status $TMPDIR/adv | grep -q '^advice: 4 items (1 stop, 1 hold)'
    printf '1\tX\tsell\t116\t0\t0\t0\t0\n' > $TMPDIR/bad.tsv
    if adv $TMPDIR/bad.tsv --out $TMPDIR/adv; then echo "bad action accepted"; exit 1; fi
    printf '1\tX\tlist\t113\t0\t0\t0\t0\n' > $TMPDIR/bad.tsv
    if adv $TMPDIR/bad.tsv --out $TMPDIR/adv; then echo "bad house accepted"; exit 1; fi
    printf '1\tX\tlist\t116\t0\t0\t0\t0\t\t2\n' > $TMPDIR/bad.tsv
    if adv $TMPDIR/bad.tsv --out $TMPDIR/adv; then echo "bad probe accepted"; exit 1; fi
    if adv $TMPDIR/advice.tsv --interval 12 --out $TMPDIR/adv; then echo "bad interval accepted"; exit 1; fi
    grep -q 'Spellblasting' $TMPDIR/adv/Advice.lua
    # The post-time price's four fields: cost, deposit, sale hours and the
    # sale prices (none: an empty list); 11 to 13 fields are refused.
    printf '13948\tRecipe: Mightfish Steak\tlist\t116\t42750\t0\t0\t5000\t\t0\t20989\t5000\t59.5\t32000,43500,45000\n5750\tGirdle\tlist\t110\t6070\t0\t0\t0\t\t0\t0\t50\t0\t\n' > $TMPDIR/sales.tsv
    adv $TMPDIR/sales.tsv --out $TMPDIR/adv
    lua -e "
      dofile('$TMPDIR/adv/Advice.lua')
      local m, g = AUCTIONATOR_NEUTRAL_HOUSE_ADVICE.items[1], AUCTIONATOR_NEUTRAL_HOUSE_ADVICE.items[2]
      assert(m.cost == 20989 and m.deposit == 5000 and m.sale_hours == 59.5, 'cost, deposit, sale hours')
      assert(#m.sales == 3 and m.sales[3] == 45000, 'sale prices')
      assert(#g.sales == 0 and g.deposit == 50, 'no sales')
    "
    printf '1\tX\tlist\t116\t0\t0\t0\t0\t\t0\t5\n' > $TMPDIR/bad.tsv
    if adv $TMPDIR/bad.tsv --out $TMPDIR/adv; then echo "11 fields accepted"; exit 1; fi
    printf '1\tX\tlist\t116\t0\t0\t0\t0\t\t0\t5\t5\t1\t5;6\n' > $TMPDIR/bad.tsv
    if adv $TMPDIR/bad.tsv --out $TMPDIR/adv; then echo "bad sale prices accepted"; exit 1; fi
    printf '# nothing\n' > $TMPDIR/empty.tsv
    adv $TMPDIR/empty.tsv --out $TMPDIR/adv
    lua -e "dofile('$TMPDIR/adv/Advice.lua'); assert(#AUCTIONATOR_NEUTRAL_HOUSE_ADVICE.items == 0)"
    # post-log: oldest first, every field on every line, the asks as a list;
    # nothing when no post is logged.
    cat > $TMPDIR/sv4.lua <<'EOF2'
    AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG = {posts = {
      {t = 1800000100, character = "Bankalt Gur", item = 13948, suffix = 0, house = 116, hours = 8, qty = 1,
        posted = 34000, posted_p = 0.4, advice = 42750, suggested = 34999, asks = {25000, 35000}},
      {t = 1800000000, item = 5750, posted = 6070, asks = {}}}}
    EOF2
    WOW_DIR=$TMPDIR/wow ${lib.getExe package} post-log $TMPDIR/sv4.lua > $TMPDIR/pl.jsonl
    duckdb -csv -noheader -c "
      SELECT item, posted, suggested, posted_p, free, len(asks) FROM read_json('$TMPDIR/pl.jsonl', format = 'newline_delimited')
    " > $TMPDIR/pl.csv
    printf '%s\n' '5750,6070,NULL,NULL,NULL,0' '13948,34000,34999,0.4,NULL,2' | diff - $TMPDIR/pl.csv
    echo 'X = 1' > $TMPDIR/sv5.lua
    test -z "$(WOW_DIR=$TMPDIR/wow ${lib.getExe package} post-log $TMPDIR/sv5.lua)"
    adv clear $TMPDIR/adv
    test ! -e $TMPDIR/adv

    # values: 1001 keys at 110 (two chunks) and one at 116 load as one table;
    # a bad house leaves the old table in place.
    { printf '# header\n'
      for i in $(seq 1 1001); do printf '110\t%d\t%d\t%d\tItem %d\t100\t300\t116\t50\n' $i $i $i $i; done
      printf '116\t15156:of the Bandit\t15156:12751\t15156\tNocturnal Cap of the Bandit\t16000\t33000\t110\t9000\n'
    } > $TMPDIR/values.tsv
    val() { WOW_DIR=$TMPDIR/wow ${lib.getExe package} values "$@"; }
    val $TMPDIR/values.tsv --deployable 929875 --share 0.5 --out $TMPDIR/val
    lua -e "
      dofile('$TMPDIR/val/Values.lua')
      local v = AUCTIONATOR_NEUTRAL_HOUSE_VALUES
      assert(v.generated > 0 and v.deployable == 929875 and v.share == 0.5, 'stamp, gold, share')
      local n = 0
      for _ in pairs(v.items[110]) do n = n + 1 end
      assert(n == 1001 and v.items[110]['1001'].cap == 100, 'every 110 key, across chunks')
      local c = v.items[116]['15156:of the Bandit']
      assert(c.id == 15156 and c.key == '15156:12751' and c.cap == 16000 and c.list == 33000 and c.sell == 110, '116 fields')
    "
    test -f $TMPDIR/val/AuctionatorNeutralHouse_Values.toc
    val status $TMPDIR/val | grep -q '^bargain table: 1002 keys'
    printf '113\t1\t1\t1\tX\t1\t2\t110\t0\n' > $TMPDIR/bad.tsv
    if val $TMPDIR/bad.tsv --out $TMPDIR/val; then echo "bad house accepted"; exit 1; fi
    grep -q 'Nocturnal Cap' $TMPDIR/val/Values.lua
    val clear $TMPDIR/val
    test ! -e $TMPDIR/val

    # price-net: installs a network that passes its test vectors, once; refuses one that doesn't.
    pn() { WOW_DIR=$TMPDIR/wow ${lib.getExe package} price-net "$@"; }
    pn ${share}/estimate-fixture.lua --out $TMPDIR/pn > $TMPDIR/pn.txt
    grep -q '^5 test vectors pass' $TMPDIR/pn.txt
    test -f $TMPDIR/pn/AuctionatorNeutralHouse_PriceNet.toc
    pn ${share}/estimate-fixture.lua --out $TMPDIR/pn > $TMPDIR/pn.txt
    grep -q '^unchanged' $TMPDIR/pn.txt
    pn status $TMPDIR/pn > $TMPDIR/pn.txt
    grep -q '^price network: made .* 5 test vectors pass' $TMPDIR/pn.txt
    sed 's/out = {\([-0-9.]*\),/out = {\1 + 1,/' ${share}/estimate-fixture.lua > $TMPDIR/badnet.lua
    if pn $TMPDIR/badnet.lua --out $TMPDIR/pn; then echo "a network failing its test vectors was installed"; exit 1; fi
    cmp -s ${share}/estimate-fixture.lua $TMPDIR/pn/Net.lua
    pn clear $TMPDIR/pn
    test ! -e $TMPDIR/pn

    # bargains: the saved lists as JSON lines
    cat > $TMPDIR/svb.lua <<'EOFB'
    AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = {lists = {{name = "Bargains: Dec 6, 15:04", created = 1796598240, house = 110,
      items = {{id = 15156, key = "15156:12751", name = 'Nocturnal "Cap"', cap = 16000, list = 33000, sell = 110, price = 6600}}}}}
    EOFB
    WOW_DIR=$TMPDIR/wow ${lib.getExe package} bargains $TMPDIR/svb.lua > $TMPDIR/b.jsonl
    duckdb -csv -noheader -c "
      SELECT name, created, house, items[1].key, items[1].name, items[1].cap, items[1].price
      FROM read_json('$TMPDIR/b.jsonl', format = 'newline_delimited')
    " > $TMPDIR/b.csv
    printf '%s\n' '"Bargains: Dec 6, 15:04",1796598240,110,15156:12751,"Nocturnal ""Cap""",16000,6600' > $TMPDIR/b.want
    diff $TMPDIR/b.want $TMPDIR/b.csv || { cat $TMPDIR/b.csv; exit 1; }

    cat > $TMPDIR/sv.lua <<'EOF'
    AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = {build = "1.60.1.1", items = {[1] = {}}, variants = {}, failed = {["2:"] = 0},
      missing = {at = 0, total = 4812, count = 37, failed = 5}}
    EOF
    WOW_DIR=$TMPDIR/wow ${lib.getExe package} item-data status $TMPDIR/sv.lua > $TMPDIR/st.txt
    grep -q '1 items, 0 gear variants, 1 failed' $TMPDIR/st.txt
    grep -q 'full scan: not read on this build yet' $TMPDIR/st.txt
    grep -q '37 of 4812 listed items without data (5 could not be loaded)' $TMPDIR/st.txt

    cat > $TMPDIR/sv2.lua <<'EOF'
    AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = {build = "1.60.1.1",
      items = {[7411] = {name = 'Infiltrator "Cloak"', sell = 129, ilvl = 31, req = 26, quality = 2, class = 4,
        subclass = 1, equip = "INVTYPE_CLOAK", bind = 2, stack = 1, seen = 1796307870}},
      variants = {["7411:"] = {name = "Infiltrator Cloak", stats = {RESISTANCE0_NAME = 22}, lines = {"a\tb"}, seen = 1},
        ["7411:12731"] = {name = "Infiltrator Cloak of Stamina", stats = {ITEM_MOD_STAMINA_SHORT = 6, RESISTANCE0_NAME = 22},
          lines = {}, seen = 1}}}
    EOF
    WOW_DIR=$TMPDIR/wow ${lib.getExe package} item-data export $TMPDIR/ix $TMPDIR/sv2.lua
    duckdb -csv -noheader -c "
      SELECT name, sell, req, bind, stack FROM '$TMPDIR/ix/items.parquet';
      SELECT bonus, stats['ITEM_MOD_STAMINA_SHORT'], len(lines) FROM '$TMPDIR/ix/variants.parquet' ORDER BY bonus;
    " > $TMPDIR/ix.csv
    printf '%s\n' '"Infiltrator ""Cloak""",129,26,2,1' '0,NULL,1' '12731,6.0,0' | diff - $TMPDIR/ix.csv

    # holdings: one character with gold, a bag, mail and an auction on each
    # house; the gold line first, then holdings by location, each house's
    # auction_house line before its auctions.
    cat > $TMPDIR/sv3.lua <<'EOF2'
    AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS = {["Fug-Gur"] = {faction = "Alliance",
      gold = {copper = 123456, updated = 1800000000},
      bags = {updated = 1800000001, slots = 22, free = 20,
        items = {{itemID = 2589, key = "2589:", name = 'Linen "Cloth"', count = 27, bound = false, slots = 2, stack = 20},
        {itemID = 2488, key = "2488:", name = "Gladius", count = 1, bound = true}}},
      mail = {updated = 1800000002, money = 5000, cod = 10000, letters = 2, lettersTotal = 3,
        items = {{itemID = 9756, key = "9756:12719", name = "Nomad Trousers of the Whale", count = 1, bound = false, daysLeft = 1.5, cod = 10000}}},
      auctions = {faction = {updated = 1800000003, auctions = {{id = 501, itemID = 2589, key = "2589:", name = "Linen Cloth",
          quantity = 20, unitBuyout = 150, status = "active", timeLeft = 25200, deposit = 240, postedQuantity = 20,
          duration = 28800, posted = 1799996400}}},
        neutral = {updated = 1800000004, auctions = {{id = 601, itemID = 2488, key = "2488:", quantity = 1,
          unitBuyout = 999, status = "sold"}}}}}}
    EOF2
    WOW_DIR=$TMPDIR/wow ${lib.getExe package} holdings $TMPDIR/sv3.lua > $TMPDIR/h.jsonl
    duckdb -csv -noheader -c "
      SELECT location, house, key, name, count, bound, unit_buyout, status, time_left_s, deposit, duration_s, days_left,
             cod, gold, mail_money, mail_letters, mail_letters_total, updated
      FROM read_json('$TMPDIR/h.jsonl', format = 'newline_delimited')
    " > $TMPDIR/h.csv
    printf '%s\n' \
      'gold,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,123456,5000,2,3,1800000000' \
      'bags,NULL,2488:,Gladius,1,true,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000001' \
      'bags,NULL,2589:,"Linen ""Cloth""",27,false,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000001' \
      'mail,NULL,9756:12719,Nomad Trousers of the Whale,1,false,NULL,NULL,NULL,NULL,NULL,1.5,10000,NULL,NULL,NULL,NULL,1800000002' \
      'auction_house,110,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000003' \
      'auction,110,2589:,Linen Cloth,20,false,150,active,25200,240,28800,NULL,NULL,NULL,NULL,NULL,NULL,1800000003' \
      'auction_house,116,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000004' \
      'auction,116,2488:,NULL,1,false,999,sold,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000004' | diff - $TMPDIR/h.csv
    duckdb -csv -noheader -c "
      SELECT location, key, slots, stack_size, bag_slots, bag_free FROM read_json('$TMPDIR/h.jsonl', format = 'newline_delimited')
      WHERE location IN ('gold', 'bags')
    " > $TMPDIR/hs.csv
    printf '%s\n' 'gold,NULL,NULL,NULL,22,20' 'bags,2488:,NULL,NULL,NULL,NULL' 'bags,2589:,2,20,NULL,NULL' | diff - $TMPDIR/hs.csv
    touch $out
  '';
}
