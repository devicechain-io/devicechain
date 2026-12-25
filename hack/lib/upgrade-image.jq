# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

def release_image($expected):
  type == "string" and
  (. == $expected or
   (startswith($expected + "@") and
    (ltrimstr($expected + "@") | test("^sha256:[0-9a-fA-F]{64}$"))));

def runtime_digest:
  if type == "string" then
    ([match("(?:^|@|://)(sha256:[0-9a-f]{64})$").captures[0].string][0])
  else null end;
