# Account whose repo hosts the sh.rcy.habit.* lexicons (_lexicon.habit.rcy.sh points at its DID).
HANDLE ?= rcy.sh

.PHONY: lexicon-check lexicon-publish lexicon-resolve

# Validate the schemas in lexicons/ locally.
lexicon-check:
	go run ./cmd/lexicons check

# Publish the schemas to $(HANDLE)'s repo, then confirm the network sees them.
# Uses ATP_APP_PASSWORD if set, otherwise prompts for an app password.
lexicon-publish:
	@pw="$$ATP_APP_PASSWORD"; \
	if [ -z "$$pw" ]; then printf 'App password for %s: ' "$(HANDLE)"; stty -echo; read pw; stty echo; echo; fi; \
	ATP_APP_PASSWORD="$$pw" go run ./cmd/lexicons publish $(HANDLE)
	go run ./cmd/lexicons resolve

# Compare what the network resolves with the local files.
lexicon-resolve:
	go run ./cmd/lexicons resolve
