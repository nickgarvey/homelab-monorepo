# The image distill.py runs in on talos (RTX 5090): PyTorch with CUDA, and
# the few libraries the steps need. Build: docker build -t reranker-distill .
FROM pytorch/pytorch:2.15.0-cuda13.4-cudnn9-runtime
# The image marks its Python as externally managed (PEP 668); in a
# single-purpose image there is nothing for that to protect.
RUN pip install --no-cache-dir --break-system-packages "transformers>=4.51" "psycopg[binary]>=3.2" "anthropic>=1.0" accelerate
COPY distill.py /app/distill.py
WORKDIR /app
ENTRYPOINT ["python", "/app/distill.py"]
