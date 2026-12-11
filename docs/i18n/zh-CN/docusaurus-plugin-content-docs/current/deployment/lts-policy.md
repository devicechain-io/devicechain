---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
draft: true
title: 长期支持政策
---

# 长期支持政策 {#long-term-support-policy}

DeviceChain 目前没有指定任何长期支持（LTS）版本线。
[版本与升级政策](./versioning-policy.md)适用于所有版本。

## 指定版本线的修复 {#fixes}

LTS 政策通过指定版本线的补丁版本公开提供安全和关键修复。关键修复涵盖数据丢失、无法启动或升级、
身份验证或租户隔离故障，以及随产品交付的依赖中可触达的漏洞。每次指定都会明确版本线和支持日期。

## 跨版本线升级 {#upgrading}

请遵循版本政策和升级路径上各版本的升级说明。常规的 `dcctl upgrade` 命令会检查正在运行的版本，
并拒绝跳过次要版本的升级。`--allow-skipped-minor` 是不受支持的覆盖选项。数据库仍会执行自身的保护措施。
