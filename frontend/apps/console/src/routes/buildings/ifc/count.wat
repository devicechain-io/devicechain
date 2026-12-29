;; Copyright The DeviceChain Authors
;; SPDX-License-Identifier: Apache-2.0

;; The source of count.wasm (`wat2wasm count.wat -o count.wasm`): how many of the first $end bytes
;; are a semicolon. The memory can grow to 256 MiB and no further.
(module
  (memory (export "memory") 1 4096)
  (func (export "count") (param $end i32) (result i32)
    (local $at i32) (local $found i32)
    (block $done
      (loop $next
        (br_if $done (i32.ge_u (local.get $at) (local.get $end)))
        (local.set $found (i32.add (local.get $found) (i32.eq (i32.load8_u (local.get $at)) (i32.const 59))))
        (local.set $at (i32.add (local.get $at) (i32.const 1)))
        (br $next)))
    (local.get $found)))
