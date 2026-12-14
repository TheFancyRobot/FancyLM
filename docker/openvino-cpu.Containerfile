FROM python:3.12-slim
RUN python3 -m pip install --no-cache-dir openvino==2026.5.1 openvino-genai==2026.5.1.0 openvino-tokenizers==2026.5.1.0 \
    && python3 -c "import openvino, openvino_genai, openvino_tokenizers"
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
USER 65534:65534
