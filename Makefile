# Build unificado: UN solo origen canonico de artefactos en repo/dist/.
# Produccion arranca repo/dist/bin/playme-daemon directamente; el daemon
# resuelve el frontend respecto a su propio ejecutable (dist/bin/../frontend).

.PHONY: all backend frontend clean

all: backend frontend

backend:
	cd backend && go build -o ../dist/bin/playme-daemon ./cmd/playme-daemon

frontend:
	npm run build

clean:
	rm -rf dist
