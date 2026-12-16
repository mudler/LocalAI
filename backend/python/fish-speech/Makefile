.PHONY: fish-speech test-source-preparation test-runtime-import
fish-speech: test-source-preparation test-runtime-import
	bash install.sh

test-source-preparation:
	bash prepare-source_test.sh

test-runtime-import:
	bash run_test.sh

.PHONY: run
run: fish-speech
	@echo "Running fish-speech..."
	bash run.sh
	@echo "fish-speech run."

.PHONY: test-unit
test-unit:
	python3 -m unittest -v prepare_upstream_test.py test_dst_format.py
	bash run_test.sh

.PHONY: test
test: fish-speech test-unit
	@echo "Testing fish-speech..."
	bash test.sh
	@echo "fish-speech tested."

.PHONY: protogen-clean
protogen-clean:
	$(RM) backend_pb2_grpc.py backend_pb2.py

.PHONY: clean
clean: protogen-clean
	rm -rf venv __pycache__
