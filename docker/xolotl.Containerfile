# Build from a prepared Xolotl checkout. No model weights go into this image.
FROM python@sha256:7a8b475003c4fe15a2cd4e55e5cfc2f3560bdc9333d624f24cdd6d4340fd7a17
COPY hip73/ /xolotl/hip73/
COPY py312/ /xolotl/py312/
COPY build-v620/strata-dsv41 /xolotl/build-v620/strata-dsv41
COPY serve/ /xolotl/serve/
COPY strata_control/ /xolotl/strata_control/
COPY strata_cli/ /xolotl/strata_cli/
COPY tools/ /xolotl/tools/
COPY LICENSE fancylm.json /xolotl/
ENV LD_LIBRARY_PATH=/xolotl/hip73 PYTHONPATH=/xolotl/py312:/xolotl:/xolotl/tools PYTHONDONTWRITEBYTECODE=1
RUN python3 -c 'import strata_tokenizer' && python3 /xolotl/serve/server.py --help >/dev/null
