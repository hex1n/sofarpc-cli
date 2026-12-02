package com.example;

import java.util.List;

/**
 * @author hex1n
 * @date 2026/12/02 11:40
 * @description Service interface the JSON fixtures call; SOFARPC's Jackson serializer reflects its parameter and return types.
 **/
public interface FixtureFacade {
    FixtureResult query(FixtureRequest request, List<String> tags);
}
