# wow-addons: snapshots of talos's WoW Forever addons, our AuctionatorNeutralHouse
# addon (neutral-house prices, a Deposit column in the Cancelling tab, buy lists
# as Auctionator shopping lists), its compatibility check against an Auctionator
# version (`nix run .#wow-addons -- check`), the collector-price data addon its
# tooltips read (`collector-data`, hourly from modules/desktop/wow/addon-data.nix),
# and the buy-list data addon (`buy-list`, written from the wow-trading skill).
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
      ./buylist-test.lua
      ./itemdata-test.lua
      ./holdings-test.lua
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
    lua ${share}/buylist-test.lua ${share}/AuctionatorNeutralHouse/BuyList.lua
    lua ${share}/itemdata-test.lua ${share}/AuctionatorNeutralHouse/ItemData.lua
    lua ${share}/holdings-test.lua ${share}/AuctionatorNeutralHouse/Holdings.lua
    lua ${share}/holdings-test.lua ${share}/AuctionatorNeutralHouse/Holdings.lua missing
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

    # buy-list: a TSV with a comment, two items and a blank line; a bad file
    # leaves the old list in place.
    printf '# id\tname\tqty\tmax\tlist\n5996\tDraught of Water Breathing\t26\t629\t1350\n249409\tCerulean Dye\t7\t10849\t0\n\n' > $TMPDIR/buy.tsv
    bl() { WOW_DIR=$TMPDIR/wow ${lib.getExe package} buy-list "$@"; }
    bl $TMPDIR/buy.tsv --name "Test carry" --out $TMPDIR/bl
    lua -e "
      dofile('$TMPDIR/bl/BuyList.lua')
      local l = AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST
      assert(l.name == 'Test carry' and l.generated > 0, 'name, stamp')
      assert(#l.items == 2, 'two items')
      local i = l.items[1]
      assert(i.id == 5996 and i.name == 'Draught of Water Breathing' and i.qty == 26 and i.max == 629 and i.list == 1350, 'fields')
    "
    test -f $TMPDIR/bl/AuctionatorNeutralHouse_BuyList.toc
    bl status $TMPDIR/bl | grep -q '^Test carry: 2 items'
    printf '5996\tBad\t0\t629\t0\n' > $TMPDIR/bad.tsv
    if bl $TMPDIR/bad.tsv --out $TMPDIR/bl; then echo "bad buy list accepted"; exit 1; fi
    grep -q 'Test carry' $TMPDIR/bl/BuyList.lua
    test ! -e $TMPDIR/bl/BuyList.lua.new
    bl clear $TMPDIR/bl
    test ! -e $TMPDIR/bl

    ir() { WOW_DIR=$TMPDIR/wow ${lib.getExe package} item-requests "$@"; }
    printf '# id\tbonus\n9756\t12719\n9756\t12719\n10331\t0\n2589\n' > $TMPDIR/req.tsv
    ir $TMPDIR/req.tsv --out $TMPDIR/ir | grep -q '(3 items)'
    lua -e "
      dofile('$TMPDIR/ir/ItemRequests.lua')
      local r = AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS
      assert(r.generated > 0 and #r.items == 3, 'three distinct items')
      assert(r.items[1][1] == 9756 and r.items[1][2] == 12719 and r.items[3][1] == 2589 and r.items[3][2] == 0, 'fields')
    "
    test -f $TMPDIR/ir/AuctionatorNeutralHouse_ItemRequests.toc
    ir status $TMPDIR/ir | grep -q '^3 items requested'
    printf 'x\t1\n' > $TMPDIR/badreq.tsv
    if ir $TMPDIR/badreq.tsv --out $TMPDIR/ir; then echo "bad item requests accepted"; exit 1; fi
    test ! -e $TMPDIR/ir/ItemRequests.lua.new
    ir clear $TMPDIR/ir
    test ! -e $TMPDIR/ir

    cat > $TMPDIR/sv.lua <<'EOF'
    AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = {build = "1.60.1.1", items = {[1] = {}}, variants = {}, failed = {["2:"] = 0},
      runs = {{started = 0, version = "1.7.6", maxLoading = 500, requested = 10, recorded = 9, requests = 4, rerequests = 1,
        answersOk = 3, answersFailed = 0, answersOther = 2, peakWaiting = 3, scanned = 7,
        failed = {unknown = 1}, latency = {3, 0, 0, 0, 0, 0, 0, 0, 0}, latencyBuckets = {0.1, 0.25, 0.5, 1, 2, 5, 10, 30},
        timeline = {{10, 5, 3, 0, 2, 4, 3, 144}}, finished = 20, seconds = 20}},
      scans = {{requested = 0, ahOpen = true, called = true, result = "nil", noData = true, rowsBefore = 0, watched = 120,
        polls = {{5, 0}, {10, 0}}, events = {{1.5, "UI_ERROR_MESSAGE", "51 | You can't do that yet"},
          {3.3, "REPLICATE_ITEM_LIST_UPDATE", "", 201, 6.5}}},
        {requested = 0, refused = "15 minutes", wait = 300, ahOpen = true, ourLast = 0},
        {requested = 0, ahOpen = true, called = true, result = "nil", dataAt = 3.3, rows = 41234, repeats = 200,
          read = {rows = 41234, new = 6000, known = 35234, seconds = 1.2}, newItems = 4347, newVariants = 2904,
          failed = 0, finishedAt = 12, polls = {}, events = {}}},
      missing = {at = 0, total = 4812, count = 37, failed = 5, ids = {1, 2}}}
    EOF
    WOW_DIR=$TMPDIR/wow ${lib.getExe package} item-data status $TMPDIR/sv.lua > $TMPDIR/st.txt
    grep -q '1 items, 0 gear variants, 1 failed' $TMPDIR/st.txt
    grep -q 'scanned 7 auctions, requested 10, recorded 9; failed: 1 unknown id' $TMPDIR/st.txt
    grep -q 'item scan: not done for this build' $TMPDIR/st.txt
    grep -q 'finished in 20 s' $TMPDIR/st.txt
    grep -q '10 5 3 0 2 4 3 144' $TMPDIR/st.txt
    grep -q 'data: none (no-data message shown)' $TMPDIR/st.txt
    grep -q "UI_ERROR_MESSAGE  51 | You can't do that yet" $TMPDIR/st.txt
    grep -q 'replicate rows polled: 5s:0 10s:0' $TMPDIR/st.txt
    grep -q 'REPLICATE_ITEM_LIST_UPDATE    (x201, last at 6.5 s)' $TMPDIR/st.txt
    grep -q 'refused (15 minutes, 300 s to wait)' $TMPDIR/st.txt
    grep -q 'read: 41234 rows, 6000 new, 35234 already known or queued, in 1.2 s' $TMPDIR/st.txt
    grep -q 'result: 4347 new items, 2904 new gear variants, 0 failed' $TMPDIR/st.txt
    grep -q '37 of 4812 listed items without data (5 could not be loaded)' $TMPDIR/st.txt

    cat > $TMPDIR/sv2.lua <<'EOF'
    AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = {build = "1.60.1.1",
      items = {[7411] = {name = 'Infiltrator "Cloak"', sell = 129, ilvl = 31, req = 26, quality = 2, class = 4,
        subclass = 1, equip = "INVTYPE_CLOAK", bind = 2, seen = 1796307870}},
      variants = {["7411:"] = {name = "Infiltrator Cloak", stats = {RESISTANCE0_NAME = 22}, lines = {"a\tb"}, seen = 1},
        ["7411:12731"] = {name = "Infiltrator Cloak of Stamina", stats = {ITEM_MOD_STAMINA_SHORT = 6, RESISTANCE0_NAME = 22},
          lines = {}, seen = 1}}}
    EOF
    WOW_DIR=$TMPDIR/wow ${lib.getExe package} item-data export $TMPDIR/ix $TMPDIR/sv2.lua
    duckdb -csv -noheader -c "
      SELECT name, sell, req, bind FROM '$TMPDIR/ix/items.parquet';
      SELECT bonus, stats['ITEM_MOD_STAMINA_SHORT'], len(lines) FROM '$TMPDIR/ix/variants.parquet' ORDER BY bonus;
    " > $TMPDIR/ix.csv
    printf '%s\n' '"Infiltrator ""Cloak""",129,26,2' '0,NULL,1' '12731,6.0,0' | diff - $TMPDIR/ix.csv

    # holdings: one character with gold, a bag, mail and an auction on each
    # house; the gold line first, then holdings by location.
    cat > $TMPDIR/sv3.lua <<'EOF2'
    AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS = {["Fug-Gur"] = {faction = "Alliance",
      gold = {copper = 123456, updated = 1800000000},
      bags = {updated = 1800000001, items = {{itemID = 2589, key = "2589:", name = 'Linen "Cloth"', count = 27, bound = false},
        {itemID = 2488, key = "2488:", name = "Gladius", count = 1, bound = true}}},
      mail = {updated = 1800000002, money = 5000, cod = 10000, letters = 2,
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
             cod, gold, mail_money, updated
      FROM read_json('$TMPDIR/h.jsonl', format = 'newline_delimited')
    " > $TMPDIR/h.csv
    printf '%s\n' \
      'gold,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,123456,5000,1800000000' \
      'bags,NULL,2488:,Gladius,1,true,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000001' \
      'bags,NULL,2589:,"Linen ""Cloth""",27,false,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000001' \
      'mail,NULL,9756:12719,Nomad Trousers of the Whale,1,false,NULL,NULL,NULL,NULL,NULL,1.5,10000,NULL,NULL,1800000002' \
      'auction,110,2589:,Linen Cloth,20,false,150,active,25200,240,28800,NULL,NULL,NULL,NULL,1800000003' \
      'auction,116,2488:,NULL,1,false,999,sold,NULL,NULL,NULL,NULL,NULL,NULL,NULL,1800000004' | diff - $TMPDIR/h.csv
    touch $out
  '';
}
