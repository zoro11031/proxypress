FROM python:3.13-slim-trixie

RUN apt-get update \
    && apt-get install -y --no-install-recommends mesa-vulkan-drivers libvulkan1 libgomp1 tesseract-ocr \
    && rm -rf /var/lib/apt/lists/*

ADD --checksum=sha256:a9fab3c770b62f2b7a35d8d6d61eb4e8b3aef79128b665c919d080b85a2292f2 \
    https://github.com/upscayl/upscayl-ncnn/releases/download/20251207-174704/upscayl-bin-20251207-174704-linux.zip /tmp/upscayl.zip
RUN python -m zipfile -e /tmp/upscayl.zip /tmp \
    && mkdir -p /opt/upscayl/models \
    && mv /tmp/upscayl-bin-*-linux/* /opt/upscayl/ \
    && chmod 755 /opt/upscayl/upscayl-bin \
    && rm -r /tmp/upscayl*

ADD --chmod=644 --checksum=sha256:171cae5968485d366b4fb575d232f98d117d94b766b15f22849cfccde40d2050 \
    https://raw.githubusercontent.com/upscayl/upscayl/v2.15.0/resources/models/ultramix-balanced-4x.bin /opt/upscayl/models/
ADD --chmod=644 --checksum=sha256:859ecba5b3592ecf3e76c93bed65e9f627b5236dd696aae5a84ecf8c93ab65ce \
    https://raw.githubusercontent.com/upscayl/upscayl/v2.15.0/resources/models/ultramix-balanced-4x.param /opt/upscayl/models/
ADD --chmod=644 --checksum=sha256:713ee713b0353afaa27976f0563a64a5043bd70b9bd8936c2e26e25ebcdbcddf \
    https://raw.githubusercontent.com/upscayl/upscayl/v2.15.0/resources/models/upscayl-standard-4x.bin /opt/upscayl/models/
ADD --chmod=644 --checksum=sha256:35330ececcea33b6c397a72548e788d5d53becee4734c50b7fada36e89f10a86 \
    https://raw.githubusercontent.com/upscayl/upscayl/v2.15.0/resources/models/upscayl-standard-4x.param /opt/upscayl/models/

RUN pip install --no-cache-dir numpy==2.6.0 opencv-python-headless==5.1.0.95 pillow==13.0.0 \
    && useradd --system --uid 10001 --no-create-home upscaler \
    && mkdir /cache && chown upscaler /cache

WORKDIR /app
COPY enhance.py server.py ./
USER upscaler

ENV CACHE=/cache PORT=8650 XDG_CACHE_HOME=/tmp HOME=/tmp PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1

EXPOSE 8650

HEALTHCHECK --interval=60s --timeout=5s --retries=3 CMD ["python", "-c", "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8650/healthz', timeout=4)"]

CMD ["python", "server.py"]
