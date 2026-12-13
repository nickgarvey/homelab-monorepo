-- Synthetic logs for ledger_test.go and annotate_test.go, as the legacy
-- plain JOURNALATOR_LOGS table. T = 1800000000. Item data: Alpha (100) sells
-- to a vendor for 10c, Beta (200) for 0c, Cnam (300) for 4c.
JOURNALATOR_LOGS = {
["Invoices"] = {
{["invoiceType"] = "buyer", ["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 10, ["value"] = 1000, ["consignment"] = 0, ["deposit"] = 0, ["time"] = 1800000000, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["invoiceType"] = "seller", ["itemName"] = "Cnam", ["count"] = 1, ["value"] = 6, ["consignment"] = 0, ["deposit"] = 1, ["time"] = 1800000900, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["invoiceType"] = "seller", ["itemName"] = "Alpha", ["count"] = 6, ["value"] = 1200, ["consignment"] = 180, ["deposit"] = 60, ["time"] = 1800003600, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["invoiceType"] = "buyer", ["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 10, ["value"] = 1500, ["consignment"] = 0, ["deposit"] = 0, ["time"] = 1800003700, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["invoiceType"] = "seller", ["itemName"] = "Alpha", ["count"] = 4, ["value"] = 800, ["consignment"] = 120, ["deposit"] = 40, ["time"] = 1800036000, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["invoiceType"] = "seller", ["itemName"] = "Mystery", ["count"] = 1, ["value"] = 100, ["consignment"] = 5, ["deposit"] = 0, ["time"] = 1800036000, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["invoiceType"] = "seller", ["itemName"] = "Nowhere", ["count"] = 1, ["value"] = 100, ["consignment"] = 15, ["deposit"] = 0, ["time"] = 1800036000, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["invoiceType"] = "seller", ["itemName"] = "Alpha", ["count"] = 2, ["value"] = 1000, ["consignment"] = 50, ["deposit"] = 4, ["time"] = 1800003600, ["source"] = {["character"] = "Main", ["realm"] = "R"}},
},
["Posting"] = {
{["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 10, ["deposit"] = 100, ["buyout"] = 150, ["time"] = 1800000060, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["itemName"] = "Beta", ["itemLink"] = "|cnIQ1:|Hitem:200::::::::21:1490:::::::::|h[Beta]|h|r", ["count"] = 3, ["deposit"] = 1, ["buyout"] = 99, ["time"] = 1800000120, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["itemName"] = "Cnam", ["itemLink"] = "|cnIQ1:|Hitem:300::::::::21:1490:::::::::|h[Cnam]|h|r", ["count"] = 5, ["deposit"] = 5, ["buyout"] = 6, ["time"] = 1800000180, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 4, ["deposit"] = 40, ["buyout"] = 200, ["time"] = 1800032400, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 2, ["deposit"] = 4, ["buyout"] = 500, ["time"] = 1800000000, ["source"] = {["character"] = "Main", ["realm"] = "R"}},
{["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 2, ["deposit"] = 20, ["buyout"] = 500, ["time"] = 1800000060, ["source"] = {["character"] = "Main", ["realm"] = "R"}},
{["itemName"] = "Cnam", ["itemLink"] = "|cnIQ1:|Hitem:300::::::::21:1490:::::::::|h[Cnam]|h|r", ["count"] = 5, ["deposit"] = 1, ["buyout"] = 6, ["time"] = 1800000100, ["source"] = {["character"] = "Main", ["realm"] = "R"}},
{["itemName"] = "Cnam", ["itemLink"] = "|cnIQ1:|Hitem:300::::::::21:1490:::::::::|h[Cnam]|h|r", ["count"] = 5, ["deposit"] = 5, ["buyout"] = 6, ["time"] = 1800000130, ["source"] = {["character"] = "Main", ["realm"] = "R"}},
},
["Failures"] = {
{["failedType"] = "cancelled", ["itemName"] = "Beta", ["itemLink"] = "|cnIQ1:|Hitem:200::::::::21:1490:::::::::|h[Beta]|h|r", ["count"] = 3, ["time"] = 1800000600, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["failedType"] = "expired", ["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 4, ["time"] = 1800029400, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
{["failedType"] = "expired", ["itemName"] = "Alpha", ["itemLink"] = "|cnIQ1:|Hitem:100::::::::21:1490:::::::::|h[Alpha]|h|r", ["count"] = 2, ["time"] = 1800032400, ["source"] = {["character"] = "Main", ["realm"] = "R"}},
{["failedType"] = "cancelled", ["itemName"] = "Cnam", ["itemLink"] = "|cnIQ1:|Hitem:300::::::::21:1490:::::::::|h[Cnam]|h|r", ["count"] = 5, ["time"] = 1800001800, ["source"] = {["character"] = "Main", ["realm"] = "R"}},
},
["Vendoring"] = {
{["vendorType"] = "sell", ["itemName"] = "Beta", ["itemLink"] = "|cnIQ1:|Hitem:200::::::::21:1490:::::::::|h[Beta]|h|r", ["count"] = 3, ["unitPrice"] = 2, ["time"] = 1800000700, ["source"] = {["character"] = "Bank", ["realm"] = "R"}},
},
["Taxis"] = {},
}
