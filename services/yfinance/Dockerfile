FROM python:3.12-slim

WORKDIR /app
RUN pip install --no-cache-dir "yfinance>=0.2.40" "pandas>=2.2.0"
COPY app.py provider.py ./

EXPOSE 9103
CMD ["python", "app.py"]
