# Rudy 文件導覽

第一次接手請讀[PM 交接與下一批啟動指令](tracking/handoff/start.md)。開發進度以[任務卡](tracking/tasks.md)為準。

| 要解決的問題 | 讀取順序 |
| --- | --- |
| 如何直連模型、P2 驗收了什麼？ | [模型呼叫](consumer-contract.md#直連模型) → [串流與工具範例](../examples/model/conversation.go) → [P2 約定與驗收](tracking/p2.md) |
| 如何直連 Agent、P3 驗收了什麼？ | [Agent 呼叫](consumer-contract.md#直連-agent) → [任務保存與接續範例](../examples/agent/task.go) → [P3 約定與驗收](tracking/p3.md) |
| 如何使用 Corgi 專案與探索？ | [Corgi 使用方式](corgi-integration.md#使用方式) → [子專案範例](../examples/corgi/provision.go) → [RU-14 約定與驗收](tracking/p4.md) |
| 如何透過 Corgi 委派與追蹤任務？ | [受管任務](corgi-integration.md#受管任務) → [任務保存與接續範例](../examples/corgi/task.go) → [RU-15 約定與驗收](tracking/p4-tasks.md) |
| 如何只換設定就切換來源、如何驗證成果結構？ | [統一執行](consumer-contract.md#統一執行) → [切換來源範例](../examples/runner/report.go) → [RU-16 約定與驗收](tracking/p5-run.md) |
| 如何觀測呼叫、如何在測試中模擬來源？ | [觀測設定](operations.md#日誌指標與追蹤) → [觀測範例](../examples/observe/observe.go) → [測試範例](../examples/rudytest/consumer_test.go) → [P5 約定與驗收](tracking/p5.md) |
| P1 提供哪些功能、如何驗收？ | [共用基礎與重播](tracking/p1.md) → [消費端範例](../examples/contract/consumer.go) → [下一批交接](tracking/handoff/start.md) |
| P0 取得哪些實測結果？ | [P0 驗收總覽](tracking/handoff/p0.md) → [三庫基準](tracking/p0/baseline.md) → [相依選型](tracking/p0/toolchain.md) → [Corgi 差異](tracking/p0/corgi.md) → [SDK 來源](tracking/p0/sdk-source.md) → [Bloodhound 重播](tracking/p0/bloodhound.md) |
| Rudy 提供什麼、誰負責哪些決策？ | [產品規格](requirements/spec.md) → [領域詞彙](../GLOSSARY.md) → [架構總覽](architecture/overview.md) |
| 某一題最後怎麼決定？ | [Q1～Q48 決策追蹤](requirements/decisions.md) → [ADR 索引](../README.md#設計決策) |
| 如何呼叫與追蹤任務？ | [消費端呼叫契約](consumer-contract.md) → [Corgi 整合契約](corgi-integration.md) → [連線與執行規則](operations.md) |
| 要先做哪一批、哪些工作能平行？ | [分批計畫與跨庫分工](tracking/implementation-plan.md) → [任務卡](tracking/tasks.md) |
| 何時可以交付或升級？ | [變更紀錄](../CHANGELOG.md) → [驗收矩陣](requirements/acceptance.md) → [模組設計、發布與升級](release.md) |
| 如何發布、協助升級或排除故障？ | [維護手冊](maintenance.md) → [批次升級](release.md#跨專案批次升級) → [真實 Gateway 驗收](../tests/gateway/README.md) |
| 如何在儲存庫內工作？ | [AGENTS.md](../AGENTS.md) → [技術](../.agent-rules/tech-stack.md)、[結構](../.agent-rules/project-structure.md)、[派工](../.agent-rules/tracking.md)、[驗證](../.agent-rules/verification.md) |

規格描述產品承諾，契約描述可觀察行為，ADR 說明取捨。任務卡記錄進度與證據，驗收矩陣定義通過條件。可用的功能與版本以[變更紀錄](../CHANGELOG.md)為準。
