# 便签（Python）

FastAPI 加 uvicorn 的便签服务。依赖写在 `requirements.txt`，连同间接依赖一起锁了版本和校验值。

在本机跑（Python 3.11 以上）：

```bash
python3 -m pip install --target deps -r requirements.txt
```

```bash
python3 app.py
```

打开 `http://127.0.0.1:8080/`。便签存在 `data/notes.json`，换目录用 `POGO_DATA_DIR`。

测试：

```bash
python3 -m pip install --target deps-test -r requirements-dev.txt
```

```bash
python3 run_tests.py
```

改了 `requirements.in` 或 `requirements-dev.in` 之后，用 `uv pip compile --python-version 3.11 --python-platform linux --generate-hashes` 重新锁一遍。

环境变量见 `.env.example`，健康检查是 `/health`。
