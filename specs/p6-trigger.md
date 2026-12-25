# P6 高级触发规则
目标是让对话 CC 的可视化规则复用 trigger_match，按 Open ID 判断发送人、真实提及和关键词组合。用户授权开发、测试和优化，本地仅更新独立 4.0，不改存量 CC。
入口索引：ConversationStandControl → cc.ts → CCWhen → deriveCCSub → matchesTrigger / classifyRoute → P5。预览只读绑定历史，使用同一 evaluateTriggerNode，不写入任务或调用模型。验证包括规则组合、历史读回、语义前置拦截、编辑回显和退出兼容。

实现见 [触发规则设计](../docs/trigger-matcher-design.md)。P6 仅编辑对话 CC，人员来源为近期历史及手工 ID。触发与上下文继续遵循原 CC 策略。专项测试已覆盖配置读写、嵌套匹配、权限和预览结果，验收方式见 [验证规范](../docs/agent-interaction-verification.md)。
