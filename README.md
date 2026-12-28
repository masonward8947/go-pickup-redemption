# 社区团购自提点核销服务

这是一道 Go 微服务功能开发题。初始工程支持团购下单、标记到货和查询订单，解题者需要增加核销码、扫码核销和核销记录查询。

## 目录

- `01_task_spec.md`：任务说明和接口约定
- `02_workspace/`：初始工程
- `03_reference_solution/`：参考解
- `04_verifier/verify.py`：黑盒验收器
- `verification/`：验证脚本、日志、错误实现补丁和另一种正确实现
- `LICENSES.md`：来源与授权

## 环境

需要 Go 1.22 或更高版本、Python 3、Bash。完整复核还需要 `patch`。验收器通过 Linux 的 `/proc` 检查两个服务是否独立运行。无需联网下载依赖。

## 启动

```bash
cd 02_workspace
PORT=8080 PICKUP_PORT=8081 DATA_DIR=/tmp/pickup-data bash run.sh
```

启动参考解时进入 `03_reference_solution/`，执行同样的命令。按 Ctrl+C 停止。使用新的空 `DATA_DIR` 可以从种子数据重新开始。

## 验收

在本目录执行：

```bash
python3 04_verifier/verify.py --candidate 03_reference_solution
python3 04_verifier/verify.py --candidate 02_workspace --mode initial
python3 verification/run_all.py
```

`verification/run_all.py` 会重新运行全部验收并覆盖对应日志。

## 参考解检查

```bash
cd 03_reference_solution
GOPROXY=off go vet ./...
GOPROXY=off go test -race ./...
```
