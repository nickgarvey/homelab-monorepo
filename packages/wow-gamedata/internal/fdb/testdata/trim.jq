# Builds forever.json.gz, the test fixture, from a full release (forever-db
# 2026.11.28.61: meta.build 2026-11-28, hash f81505cfb7eedb18):
#   jq -c -f trim.jq forever.json | gzip -9n > forever.json.gz
# Per table: the first 3 small entries plus the ids the tests and the API
# look at, with inner lists cut to 5.
def want: {
  item: ["3712","3713","250068","250176","8924","1082","2699"],
  npc: ["2622","249224","343"], quest: ["92"], qg: ["92"], qe: ["92"], qx: ["92"], qrw: ["92"],
  rew: ["1082","2699"], drop: ["3712","250176"], vend: ["8924"], spw: ["c2622","c343"],
  spz: ["c2622","c343"], ieff: ["250176"], sla: ["1250145"]
};
def cut($t): if ($t|IN("drop","odrop","idrop","vend","rew","ieff","sla","qg","qe")) then .[:5] elif $t == "spw" then map(.[:7]) elif $t == "spz" then map_values(.[:6]) else . end;
. as $db
| want as $w
| with_entries(
    .key as $t
    | if $t == "meta" then .
      elif (.value|type) != "object" then .
      else .value |= (
        (to_entries | map(select((.value|tostring|length) < 1500)) | .[:3]) as $first
        | ([$w[$t][]? as $k | select(has($k)) | {key: $k, value: .[$k]}]) as $named
        | ($first + $named) | unique_by(.key)
        | map(.value |= (if $t == "vendx" then (to_entries[:5] | from_entries) else cut($t) end))
        | from_entries)
      end)
