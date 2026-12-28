.PHONY: chatterbox
chatterbox:
	bash install.sh

.PHONY: run
run: chatterbox
	@echo "Running chatterbox..."
	bash run.sh
	@echo "chatterbox run."

.PHONY: test
test: chatterbox
	@echo "Testing chatterbox..."
	bash test.sh
	@echo "chatterbox tested."

.PHONY: protogen-clean
protogen-clean:
	$(RM) backend_pb2_grpc.py backend_pb2.py

.PHONY: clean
clean: protogen-clean
	rm -rf venv __pycache__