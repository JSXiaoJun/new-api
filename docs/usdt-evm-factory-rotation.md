# USDT EVM 收款地址轮换（v2）

当 EVM 网络的 `DepositFactory` 需要更换 owner / destination，或出于安全原因需要更换工厂时，不能直接修改现有网络的工厂地址：已经发给用户的地址来自旧工厂，直接改配置会让旧地址上的充值无法核验和归集。

本仓库用**新的内部网络标识**承载新工厂，同时保留旧标识：

| 旧标识（旧地址） | 新标识（用户可见的新地址） | 链 |
| --- | --- | --- |
| `bsc` | `bsc_v2` | BSC (BEP20)，chain id 56 |
| `arbitrum` | `arbitrum_v2` | Arbitrum One，chain id 42161 |
| `polygon` | `polygon_v2` | Polygon PoS，chain id 137 |

- `bsc_v2` / `arbitrum_v2` / `polygon_v2` 与旧标识是**同一条链、同一个 USDT 合约**，只是地址由新工厂派生。
- 轮换后旧标识保持 `verified`，继续在扫链服务的监看列表中；旧地址上的充值、归集仍然有效，但后台会把旧标识标记为 **Legacy**，不再展示给用户。
- 用户页面只显示新标识；网络名称不变。充值记录通过 `chain_name` 显示网络名称。
- TRON 不在轮换范围内。

## 操作步骤

1. **先升级扫链服务**，使其内置 `_v2` 链并配置：
   - `RPC_BSC_V2`、`RPC_ARBITRUM_V2`、`RPC_POLYGON_V2`（通常与旧链使用同一组 RPC）；
   - 如旧链配置了 `ALERT_EXPECTED_DESTINATION_POLYGON`、`ALERT_SWEEP_COST_BSC`、`ALERT_GAS_MIN_BSC`、`ALERT_SWEEP_COST_ARBITRUM` 等逐链告警参数，为对应的 `*_V2` 链补一份相同配置（变量名中的链标识改为大写，如 `ALERT_EXPECTED_DESTINATION_POLYGON_V2`）。
2. 备份 new-api 数据库（至少 `options` 和 `usdt_deposit_addresses` 表）。
3. 在 new-api 的 `.env` 中设置新工厂地址并重启（仅 master 节点执行；重复执行是幂等的）：

   ```dotenv
   USDT_MIGRATE_EVM_FACTORY=0x新工厂地址
   ```

4. 启动日志出现
   `USDT EVM factory migration complete factory=... newly_issued=... chains=[...]`
   表示成功；若出现 `USDT EVM factory migration failed: ...`，旧链配置不会被切换，可修复原因（例如 RPC 不可用或节点不足两家服务商）后重启重试。
5. 确认成功后可删除 `USDT_MIGRATE_EVM_FACTORY`，以避免以后再次误触发。

> 蓝绿部署（如 `/opt/new-api/bluegreen.sh update`）：把变量写进两个槽位共用的 `app.env`，再执行一次正常的 `update`。新槽位启动时先执行迁移；迁移失败会让新进程直接启动失败、`/api/status` 不可用，蓝绿脚本不会切 Nginx，旧槽位继续服务，排查后重试即可。迁移成功则新槽位就绪后照常切换。迁移成功后不要用旧镜像回滚，旧镜像不认识 `_v2` 标识。

## 迁移做了什么

1. 用旧链已有的两家独立 RPC 节点在新 `_v2` 链上校验新工厂（实现地址、create2 前缀、walletAddress、探针钱包、目的地址非零）。三条 EVM 链全部校验通过前，不会切换任何一条链。
2. 记录旧链的旧工厂/当前配置不动，把旧链 `enabled` 设为 `false`、保持 `verified`；把新链设为 `verified`、`enabled`，并沿用旧链的节点、最终性、最小金额与归集门槛。
3. 为每条旧链上已存在的每个地址行，在同一新链标识下创建新地址行：沿用该用户原来的 salt（因此地址确定且新用户后续也按同一 salt 生成），地址由新工厂、新实现和该 salt 计算。
4. 迁移是幂等的：已校验的新链不会重复校验，已存在的新地址不会重复创建；中途失败可重试补齐缺失的新地址。

## 扫描服务协议

无需修改扫描协议或数据库结构：`BuildScannerState` 同时下发旧链和新链配置，旧地址保持在旧链标识下，新地址在新链标识下。扫描服务按各自链的工厂归集。
